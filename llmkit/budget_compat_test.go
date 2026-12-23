package llmkit

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

// These synthetic cases use the state wire format rather than internal snapshot
// types, so the same checks can run against both 9adbf33 and its successor.
const compatFixtureDir = "testdata/budget-compat"
const compatPixel = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jG1sAAAAASUVORK5CYII="

const compatStructuredSummary = "[TRACE_STATE]\nTopic: 矩阵分解\nPath:\n- 特征值\nStage: 奇异值\nProgress:\n- 已确认秩的定义\nOpen Questions: 低秩近似\nConstraints: 保留公式\n[/TRACE_STATE]"

type compatCase struct {
	name      string
	turns     string
	metadata  string
	count     int
	covered   int
	trace     string
	rollback  int
	rollCover int
	rollTrace string
}

func compatCases() []compatCase {
	textTurn := func(question, answer string) string {
		return fmt.Sprintf(`{"user":{"role":"user","content":%q},"assistant":{"role":"assistant","content":%q}}`, question, answer)
	}
	one := textTurn("What is an eigenvector?", "A nonzero vector v satisfying Av = λv.")
	two := textTurn("如何验证？", "检查 $Av=\\lambda v$。")
	three := textTurn("给出例子", "对角矩阵的标准基向量。")
	four := textTurn("继续", "讨论奇异值分解。")
	five := textTurn("保留来源", "参见 QA sample.pdf 第 7 页。")
	allTurns := strings.Join([]string{one, two, three, four, five}, ",")
	image := fmt.Sprintf(`{"type":"image_url","image_url":{"url":"data:image/png;base64,%s","detail":"auto"}}`, compatPixel)
	imageTurn := fmt.Sprintf(`{"user":{"role":"user","content":[{"type":"text","text":"Explain this pixel"},%s]},"assistant":{"role":"assistant","content":"A synthetic image."}}`, image)
	selectionTurn := `{"evidence":"QA sample.pdf | page 2 | selected text: A = UΣVᵀ","user":{"role":"user","content":"说明选文"},"assistant":{"role":"assistant","content":"这是奇异值分解。"}}`
	batchTurn := `{"user":{"role":"user","content":"Read pages 2 and 7"},"tool_messages":[{"role":"assistant","tool_calls":[{"id":"qa-pages","type":"function","function":{"name":"read_pdf_pages","arguments":"{\"pages\":[2,7]}"}}]},{"role":"tool","tool_call_id":"qa-pages","content":"Page 2: definitions; page 7: theorem."}],"assistant":{"role":"assistant","content":"Definition on p. 2 and theorem on p. 7."}}`
	screenshotTurn := fmt.Sprintf(`{"evidence":"QA sample.pdf | page 7","user":{"role":"user","content":"Read Figure 1"},"tool_messages":[{"role":"assistant","tool_calls":[{"id":"qa-shot","type":"function","function":{"name":"capture_pdf_page","arguments":"{\"page\":7}"}}]},{"role":"tool","tool_call_id":"qa-shot","content":"Figure 1 screenshot from page 7."},{"role":"user","content":[{"type":"text","text":"Saved screenshot"},%s]}],"assistant":{"role":"assistant","content":"Figure 1 shows a pixel. [Page 7]"}}`, image)
	compactMetadata := func(covered int, trace string, snapshots string) string {
		return fmt.Sprintf(`,"summary_covered_turns":%d,"trace":%q,"trace_history":[%s]`, covered, trace, snapshots)
	}
	return []compatCase{
		{name: "C01-empty"},
		{name: "C02-text", turns: one, count: 1},
		{name: "C03-chinese", turns: strings.Join([]string{one, two, three}, ","), count: 3},
		{name: "C04-markdown-latex", turns: textTurn("# 公式与段落\n$$A=U\\Sigma V^T$$", "**结论**\n\n`rank(A)` 为非零奇异值的数量。"), count: 1, metadata: `,"current_parts":[{"type":"text","text":"draft"}],"system_prompt":{"role":"system","content":"Synthetic custom instruction"}`},
		{name: "C05-image", turns: imageTurn, count: 1},
		{name: "C06-pdf-selection", turns: selectionTurn, count: 1},
		{name: "C07-batch-tool", turns: batchTurn, count: 1},
		{name: "C08-screenshot-reference", turns: screenshotTurn, count: 1},
		{name: "C09-one-summary", turns: allTurns, count: 5, covered: 2, trace: "summary through turn 2", rollback: 4, metadata: compactMetadata(2, "summary through turn 2", `{"turn_count":2,"trace_state":"summary through turn 2"}`)},
		{name: "C10-multiple-summaries", turns: allTurns, count: 5, covered: 4, trace: "summary through turn 4", rollback: 2, rollCover: 2, rollTrace: "summary through turn 2", metadata: compactMetadata(4, "summary through turn 4", `{"turn_count":2,"trace_state":"summary through turn 2"},{"turn_count":4,"trace_state":"summary through turn 4"}`)},
		{name: "C11-structured-learning", turns: allTurns, count: 5, trace: compatStructuredSummary, metadata: fmt.Sprintf(`,"trace":%q,"trace_history":[{"turn_count":3,"trace_state":%q}]`, compatStructuredSummary, compatStructuredSummary)},
		{name: "C12-legacy-message-array", count: 2, covered: 1, trace: "legacy compressed turn", metadata: `{"history":[{"role":"user","content":"Legacy question"},{"role":"assistant","reasoning_content":"Legacy reasoning","content":"Legacy answer"},{"role":"user","content":"Legacy follow-up"},{"role":"assistant","content":"Legacy response"}],"summary_covered_messages":2,"trace":"legacy compressed turn","trace_history":[{"message_index":2,"trace_state":"legacy compressed turn"}],"window_size":6,"max_history":0,"request_options":{"Temperature":0.2,"MaxTokens":1024,"TopP":1},"current_parts":[{"type":"text","text":"legacy draft"}]}`},
	}
}

type compatibilityConversation interface {
	ImportJSON(string) error
	ExportJSON() (string, error)
	RollbackMessages(int) int
	SetContextBudget(int, int)
	AddText(string) *Conversation
	Send(context.Context) (string, error)
}

func newCompatibilityConversation(client *Client) compatibilityConversation {
	conv := client.NewTracedConversation(nil)
	conv.SetContextBudget(256*1024, 6)
	return conv
}

func compatSeed(c compatCase) string {
	if c.name == "C12-legacy-message-array" {
		return c.metadata
	}
	return fmt.Sprintf(`{"turns":[%s],"max_history":0,"request_options":{"Temperature":0.2,"MaxTokens":1024,"TopP":1}%s}`, c.turns, c.metadata)
}

func compatDecode(t *testing.T, data string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(data), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// Opt-in generation is run in an archived checkout of 9adbf33 to freeze its
// actual exported states. The C12 input retains its older message-array format.
func TestBudgetCompatibilityGenerate(t *testing.T) {
	output := os.Getenv("HREADER_COMPAT_GENERATE_DIR")
	if output == "" {
		t.Skip("fixture generation is opt-in")
	}
	if err := os.MkdirAll(output, 0755); err != nil {
		t.Fatal(err)
	}
	for _, c := range compatCases() {
		data := compatSeed(c)
		conv := newCompatibilityConversation(&Client{})
		if err := conv.ImportJSON(data); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if c.name != "C12-legacy-message-array" {
			var err error
			data, err = conv.ExportJSON()
			if err != nil {
				t.Fatal(err)
			}
		}
		var pretty strings.Builder
		var value any
		if err := json.Unmarshal([]byte(data), &value); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		pretty.Write(encoded)
		pretty.WriteByte('\n')
		if err := os.WriteFile(filepath.Join(output, c.name+".json"), []byte(pretty.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func compatFixture(t *testing.T, dir string, c compatCase) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, c.name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func compatTrace(value any) string {
	trace, _ := value.(string)
	if strings.TrimSpace(trace) == "[TRACE_STATE]\nTopic:\nPath:\n- \nStage:\nProgress:\n- \nOpen Questions:\nConstraints:\n[/TRACE_STATE]" {
		return ""
	}
	return trace
}

func compatCovered(value any) int {
	covered, _ := value.(float64)
	return int(covered)
}

func compatAssertState(t *testing.T, c compatCase, expected, actual map[string]any) {
	t.Helper()
	turns, ok := actual["turns"].([]any)
	if !ok || len(turns) != c.count {
		t.Fatalf("turn count: got %v, want %d", actual["turns"], c.count)
	}
	for _, field := range []string{"turns", "current_parts", "max_history", "request_options", "trace_history"} {
		if !reflect.DeepEqual(expected[field], actual[field]) {
			t.Errorf("%s changed: got %#v, want %#v", field, actual[field], expected[field])
		}
	}
	if compatTrace(actual["trace"]) != c.trace || compatCovered(actual["summary_covered_turns"]) != c.covered {
		t.Fatalf("summary changed: trace=%q coverage=%d", actual["trace"], compatCovered(actual["summary_covered_turns"]))
	}
	if c.name == "C04-markdown-latex" && !reflect.DeepEqual(expected["system_prompt"], actual["system_prompt"]) {
		t.Errorf("saved custom instruction changed: %#v", actual["system_prompt"])
	}
	if c.name == "C05-image" || c.name == "C08-screenshot-reference" {
		data, err := base64.StdEncoding.DecodeString(compatPixel)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(actual["turns"])
		const prefix = "data:image/png;base64,"
		_, after, ok := strings.Cut(string(encoded), prefix)
		if !ok {
			t.Fatal("lost embedded image")
		}
		actualBytes, err := base64.StdEncoding.DecodeString(strings.SplitN(after, `"`, 2)[0])
		if err != nil || sha256.Sum256(actualBytes) != sha256.Sum256(data) {
			t.Fatal("image attachment hash changed")
		}
	}
}

// Run with HREADER_COMPAT_EXPORT_DIR in the new version, then with
// HREADER_COMPAT_REIMPORT_DIR in 9adbf33 to exercise its real reader.
func TestBudgetCompatibilityFixtures(t *testing.T) {
	output := os.Getenv("HREADER_COMPAT_EXPORT_DIR")
	input := os.Getenv("HREADER_COMPAT_REIMPORT_DIR")
	if output != "" {
		if err := os.MkdirAll(output, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range compatCases() {
		t.Run(c.name, func(t *testing.T) {
			baseline := compatFixture(t, compatFixtureDir, c)
			migrated, _, err := MigrateConversationJSON(baseline)
			if err != nil {
				t.Fatal(err)
			}
			expected := compatDecode(t, migrated)
			data := baseline
			if input != "" {
				data = compatFixture(t, input, c)
			}
			conv := newCompatibilityConversation(&Client{})
			if err := conv.ImportJSON(data); err != nil {
				t.Fatal(err)
			}
			saved, err := conv.ExportJSON()
			if err != nil {
				t.Fatal(err)
			}
			compatAssertState(t, c, expected, compatDecode(t, saved))
			if output != "" {
				if err := os.WriteFile(filepath.Join(output, c.name+".json"), []byte(saved), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := conv.ImportJSON(saved); err != nil {
				t.Fatal(err)
			}
			if c.rollback > 0 {
				if count := conv.RollbackMessages(c.rollback); count != c.rollback {
					t.Fatalf("rollback removed %d turns, want %d", count, c.rollback)
				}
				rolled, err := conv.ExportJSON()
				if err != nil {
					t.Fatal(err)
				}
				state := compatDecode(t, rolled)
				if !reflect.DeepEqual(state["turns"], expected["turns"].([]any)[:c.count-c.rollback]) || compatTrace(state["trace"]) != c.rollTrace || compatCovered(state["summary_covered_turns"]) != c.rollCover {
					t.Fatalf("rollback changed surviving data or summary: %s", rolled)
				}
			}
		})
	}
}

func TestBudgetCompatibilityContinue(t *testing.T) {
	c := compatCases()[2]
	config := openai.DefaultConfig("synthetic-key")
	config.HTTPClient = &http.Client{Transport: toolTestTransport(func(request *http.Request) (*http.Response, error) {
		var body openai.ChatCompletionRequest
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			return nil, err
		}
		var userMessages []string
		for _, message := range body.Messages {
			if message.Role == openai.ChatMessageRoleUser {
				userMessages = append(userMessages, message.Content)
			}
		}
		if !reflect.DeepEqual(userMessages, []string{"What is an eigenvector?", "如何验证？", "给出例子", "Compatibility follow-up"}) {
			t.Errorf("follow-up history: %#v", userMessages)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"Compatibility answer"}}]}`))}, nil
	})}
	conv := newCompatibilityConversation(&Client{client: openai.NewClientWithConfig(config), model: "test-model"})
	baseline := compatFixture(t, compatFixtureDir, c)
	if err := conv.ImportJSON(baseline); err != nil {
		t.Fatal(err)
	}
	conv.AddText("Compatibility follow-up")
	if answer, err := conv.Send(context.Background()); answer != "Compatibility answer" || err != nil {
		t.Fatalf("continue: %q %v", answer, err)
	}
	saved, err := conv.ExportJSON()
	if err != nil {
		t.Fatal(err)
	}
	state := compatDecode(t, saved)
	turns := state["turns"].([]any)
	if len(turns) != c.count+1 || !reflect.DeepEqual(turns[:c.count], compatDecode(t, baseline)["turns"]) {
		t.Fatal("continuation changed original history")
	}
	if err := newCompatibilityConversation(&Client{}).ImportJSON(saved); err != nil {
		t.Fatal(err)
	}
}
