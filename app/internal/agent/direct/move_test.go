package direct

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMoveKeepsTheConversation(t *testing.T) {
	client := Client{HistoryDir: t.TempDir()}
	id := "direct-00000000-0000-4000-8000-000000000001"
	path := filepath.Join(client.HistoryDir, id+".json")
	data, _ := json.Marshal(conversation{WorkDir: "/old", Messages: []Message{{Role: "user", Content: "remember"}}})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := client.Move(id, "/new"); err != nil || got != id {
		t.Fatalf("move: %q %v", got, err)
	}
	var moved conversation
	data, _ = os.ReadFile(path)
	if err := json.Unmarshal(data, &moved); err != nil || moved.WorkDir != "/new" || len(moved.Messages) != 1 {
		t.Fatalf("moved: %+v %v", moved, err)
	}
	for _, bad := range []string{"", "ses_1", "direct-../../x"} {
		if _, err := client.Move(bad, "/new"); err == nil {
			t.Fatalf("moved %q", bad)
		}
	}
}
