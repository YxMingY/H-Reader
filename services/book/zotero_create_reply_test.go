package book

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAttachmentCreationResponses(t *testing.T) {
	for _, tc := range []struct{ body, key, problem string }{
		{`{"successful":{"0":{"key":"ABCD2345","data":{"collections":["BCDE3456"]}}},"failed":{}}`, "ABCD2345", ""},
		{`{"success":{"0":"ABCD2345"}}`, "ABCD2345", ""},
		{`{"failed":{"0":{"code":400,"message":"Invalid collection"}}}`, "", "Invalid collection"},
		{`{"unchanged":{"0":"ABCD2345"}}`, "", "核对"},
		{`{"successful":{"0":{"key":"ABCD2345"}},"success":{"0":"BCDE3456"}}`, "", "核对"},
	} {
		var r attachmentCreateReply
		if err := json.Unmarshal([]byte(tc.body), &r); err != nil {
			t.Fatal(err)
		}
		k, err := r.createdKey()
		if k != tc.key || (err == nil) != (tc.problem == "") || (err != nil && !strings.Contains(err.Error(), tc.problem)) {
			t.Errorf("%s: %q %v", tc.body, k, err)
		}
	}
}

func TestZoteroAttachmentFieldOrder(t *testing.T) {
	body, err := json.Marshal([]any{newPDFAttachment("论文 A.pdf", []string{"BCDE3456"})})
	if err != nil {
		t.Fatal(err)
	}
	raw := string(body)
	mode := strings.Index(raw, `"linkMode":"imported_file"`)
	if mode < 0 || strings.Index(raw, `"filename":"论文 A.pdf"`) < mode || !strings.Contains(raw, `"collections":["BCDE3456"]`) {
		t.Fatalf("invalid Zotero collection attachment: %s", raw)
	}
}
