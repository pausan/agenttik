package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/pausan/agenttik/app/internal/agent/direct"
	"github.com/pausan/agenttik/app/internal/process"
)

// MoveConversation copies a CLI conversation into workDir. The CLI ties one
// to the folder it began in and hangs when asked to resume it elsewhere, but
// takes an exported copy that names the new folder.
func (p *Provider) MoveConversation(ctx context.Context, accountHome, id, workDir string) (string, error) {
	if !strings.HasPrefix(id, "ses_") {
		client := direct.Client{HistoryDir: p.historyDir(accountHome)}
		return client.Move(id, workDir)
	}
	exported, err := p.cli(ctx, accountHome, workDir, "export", id)
	if err != nil {
		return "", err
	}
	copied, newID, err := relocate(exported, id, workDir, strings.ReplaceAll(uuid.NewString(), "-", "")[:8])
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "agenttik-move-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "conversation.json")
	if err := os.WriteFile(file, copied, 0600); err != nil {
		return "", err
	}
	if _, err := p.cli(ctx, accountHome, workDir, "import", file); err != nil {
		return "", err
	}
	return newID, nil
}

func (p *Provider) cli(ctx context.Context, accountHome, dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, Binary, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "OPENCODE_DISABLE_AUTOUPDATE=true", "OPENCODE_AUTO_SHARE=false")
	if accountHome != "" {
		cmd.Env = append(cmd.Env, "XDG_DATA_HOME="+accountHome)
	}
	process.Configure(cmd)
	cmd.Cancel = func() error { return process.Kill(cmd.Process) }
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("opencode %s: %w", args[0], err)
	}
	return out, nil
}

var exportedID = regexp.MustCompile(`"(?:ses|msg|prt)_[A-Za-z0-9]{12,}"`)

// relocate rewrites an exported conversation to live in another folder. Every
// id gets a new ending, since the original keeps its own; the start, which
// orders messages, stays.
func relocate(exported []byte, id, workDir, ending string) (copied []byte, newID string, err error) {
	exported = exportedID.ReplaceAllFunc(exported, func(quoted []byte) []byte {
		out := bytes.Clone(quoted)
		copy(out[len(out)-1-len(ending):], ending)
		return out
	})
	decoder := json.NewDecoder(bytes.NewReader(exported))
	decoder.UseNumber()
	var conversation struct {
		Info     map[string]any   `json:"info"`
		Messages []map[string]any `json:"messages"`
	}
	if err := decoder.Decode(&conversation); err != nil {
		return nil, "", fmt.Errorf("read exported conversation: %w", err)
	}
	newID, _ = conversation.Info["id"].(string)
	if newID == "" || newID == id {
		return nil, "", fmt.Errorf("exported conversation has no usable id")
	}
	conversation.Info["directory"] = workDir
	for _, message := range conversation.Messages {
		info, _ := message["info"].(map[string]any)
		if path, ok := info["path"].(map[string]any); ok {
			path["cwd"], path["root"] = workDir, workDir
		}
	}
	copied, err = json.Marshal(conversation)
	return copied, newID, err
}
