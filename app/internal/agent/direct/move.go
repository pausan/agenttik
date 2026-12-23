package direct

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// Move lets a saved conversation carry on in another folder.
func (p *Client) Move(id, workDir string) (string, error) {
	if _, err := uuid.Parse(strings.TrimPrefix(id, "direct-")); err != nil || !strings.HasPrefix(id, "direct-") {
		return "", fmt.Errorf("invalid API conversation id")
	}
	path := filepath.Join(p.HistoryDir, id+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var history conversation
	if err := json.Unmarshal(data, &history); err != nil {
		return "", fmt.Errorf("cannot read API conversation")
	}
	history.WorkDir = workDir
	if data, err = json.Marshal(history); err != nil {
		return "", err
	}
	return id, PrivateWrite(path, data)
}
