package database

import (
	"encoding/json"

	"hreader/llmkit"
)

// V1 files remain untouched. Validate legacy conversions through the normal
// import entry point before allowing the new database to be published.
func migrateState(original string) (string, error) {
	state, changed, err := llmkit.MigrateConversationJSON(original)
	if err != nil || !changed {
		return state, err
	}
	var fields document
	if err = json.Unmarshal([]byte(state), &fields); err != nil {
		return "", err
	}
	client := &llmkit.Client{}
	if fields["window_size"] != nil {
		err = client.NewWindowConversation().ImportJSON(state)
	} else {
		err = client.NewBudgetConversation().ImportJSON(state)
	}
	return state, err
}
