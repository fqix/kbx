package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"sigs.k8s.io/yaml"

	"github.com/fqix/theseus/internal/chat"
	"github.com/fqix/theseus/internal/model"
)

// Skills are folders with a SKILL.md the user has installed. The model gets
// their names and descriptions and loads one when it fits; Theseus only reads them
// and runs nothing in them.

// ChatSkill is an installed skill.
type ChatSkill struct {
	ID          string `json:"id"` // its folder's name, with "custom:" before it in the user's other folder
	Name        string `json:"name"`
	Description string `json:"description"`
	dir         string
}

const maxSkillFile = 1 << 20

// Skills lists the installed skills: those of the user's other folder, then
// those in ~/.agents/skills.
func (s *ChatService) Skills() ([]ChatSkill, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	return s.skills(&cfg.Chat)
}

func (s *ChatService) skills(c *model.ChatSettings) ([]ChatSkill, error) {
	out := []ChatSkill{}
	home := s.core.opts.Home
	type root struct{ dir, prefix string }
	roots := []root{{filepath.Join(home, ".agents", "skills"), ""}}
	if c.SkillsDir != "" {
		roots = slices.Insert(roots, 0, root{expandUserHome(home, c.SkillsDir), "custom:"})
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root.dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the skills: %w", err)
		}
		for _, e := range entries {
			dir := filepath.Join(root.dir, e.Name())
			text, err := readSkillFile(dir, "SKILL.md")
			if err != nil {
				continue // not a skill
			}
			sk := ChatSkill{ID: root.prefix + e.Name(), dir: dir}
			var head struct{ Name, Description string }
			if front, ok := frontMatter(text); ok && yaml.Unmarshal([]byte(front), &head) == nil && head.Description != "" {
				sk.Name, sk.Description = head.Name, strings.Join(strings.Fields(head.Description), " ")
				if sk.Name == "" {
					sk.Name = e.Name()
				}
				out = append(out, sk)
			}
		}
	}
	return out, nil
}

func frontMatter(text string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "---\n")
	if !ok {
		return "", false
	}
	front, _, ok := strings.Cut(rest, "\n---")
	return front, ok
}

// readSkillFile reads a text file of a skill; names cannot lead out of its folder.
func readSkillFile(dir, name string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(name))
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a file", name)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSkillFile+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxSkillFile || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", fmt.Errorf("%s is not a text file of at most 1 MB", name)
	}
	return string(b), nil
}

// skillTools are offered to API models next to the cluster tools.
var skillTools = []chat.Tool{
	{
		Name:        "use_skill",
		Description: "Load the instructions of a skill listed in the <skills> part of a message. Use it when the skill fits the task, before you start on it.",
		Schema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"skill"}, "properties": map[string]any{
			"skill": map[string]any{"type": "string", "description": "the skill's id from the list"},
		}},
	},
	{
		Name:        "read_skill_file",
		Description: "Read a text file that comes with a skill, as its instructions refer to it. Scripts can be read but not run.",
		Schema: map[string]any{"type": "object", "additionalProperties": false, "required": []string{"skill", "path"}, "properties": map[string]any{
			"skill": map[string]any{"type": "string", "description": "the skill's id from the list"},
			"path":  map[string]any{"type": "string", "description": "path relative to the skill's folder"},
		}},
	},
}

// callSkill runs one of skillTools.
func (s *ChatService) callSkill(c *chatSession, call chat.Call) (string, bool) {
	return c.tools.reported(call.Name, string(call.Args), func() (string, bool) {
		var in struct{ Skill, Path string }
		if err := json.Unmarshal(call.Args, &in); err != nil {
			return err.Error(), true
		}
		list, err := s.Skills()
		if err != nil {
			return err.Error(), true
		}
		i := slices.IndexFunc(list, func(k ChatSkill) bool { return k.ID == in.Skill })
		if i < 0 {
			return fmt.Sprintf("there is no skill %q; use an id from the <skills> list", in.Skill), true
		}
		file := in.Path
		if call.Name == "use_skill" {
			file = "SKILL.md"
		}
		text, err := readSkillFile(list[i].dir, file)
		if err != nil {
			return err.Error(), true
		}
		return text, false
	})
}

// chatRules is the part of a message with the user's templates and skills.
func (s *ChatService) chatRules(c *model.ChatSettings, conf model.ChatConfig, msg ChatMessage) (string, error) {
	var b strings.Builder
	for _, t := range c.Templates {
		if slices.Contains(msg.Templates, t.ID) {
			fmt.Fprintf(&b, "<user_rules name=%q>\n%s\n</user_rules>\n", t.Name, t.Content)
		}
	}
	if isAgent(conf.Kind) || len(msg.Skills) == 0 && !c.SkillsAuto {
		return b.String(), nil
	}
	list, err := s.skills(c)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, k := range list {
		picked := slices.Contains(msg.Skills, k.ID)
		if !picked && !c.SkillsAuto {
			continue
		}
		line := fmt.Sprintf("- id %q (%s): %s", k.ID, k.Name, k.Description)
		if picked {
			line += " [picked by the user for this chat]"
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		b.WriteString("<skills>\n" + strings.Join(lines, "\n") + "\n</skills>\n")
	}
	return b.String(), nil
}
