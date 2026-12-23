package opencode

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRelocateCopiesAConversationToAnotherFolder(t *testing.T) {
	exported := `{"info":{"id":"ses_d5bc90dadffecc0IB3CXHvePwB","directory":"/old","time":{"created":1790000000123}},
"messages":[{"info":{"id":"msg_d5bc90dadffecc0IB3CXHvePwC","sessionID":"ses_d5bc90dadffecc0IB3CXHvePwB","path":{"cwd":"/old","root":"/old"}},
"parts":[{"id":"prt_d5bc90dadffecc0IB3CXHvePwD","messageID":"msg_d5bc90dadffecc0IB3CXHvePwC","text":"see /old and \"ses_d5bc90dadffecc0IB3CXHvePwB\""}]}]}`
	copied, id, err := relocate([]byte(exported), "ses_d5bc90dadffecc0IB3CXHvePwB", "/new", "12345678")
	if err != nil {
		t.Fatal(err)
	}
	if id != "ses_d5bc90dadffecc0IB312345678" {
		t.Fatalf("id = %q", id)
	}
	var got struct {
		Info struct {
			ID, Directory string
			Time          struct{ Created int64 }
		}
		Messages []struct {
			Info struct {
				ID, SessionID string
				Path          struct{ Cwd, Root string }
			}
			Parts []struct{ ID, MessageID, Text string }
		}
	}
	if err := json.Unmarshal(copied, &got); err != nil {
		t.Fatal(err)
	}
	m := got.Messages[0]
	if got.Info.ID != id || got.Info.Directory != "/new" || got.Info.Time.Created != 1790000000123 ||
		m.Info.SessionID != id || m.Info.Path.Cwd != "/new" || m.Info.Path.Root != "/new" ||
		m.Parts[0].MessageID != m.Info.ID || strings.HasSuffix(m.Parts[0].ID, "PwD") {
		t.Fatalf("copied: %s", copied)
	}
	if !strings.Contains(m.Parts[0].Text, `/old and "ses_d5bc90dadffecc0IB3CXHvePwB"`) {
		t.Fatalf("what was said changed: %q", m.Parts[0].Text)
	}
}
