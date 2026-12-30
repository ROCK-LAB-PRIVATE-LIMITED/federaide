package memory

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/i18n"
	"go.yaml.in/yaml/v3"
)

const localSkillLimit = 64 << 10

var skillFolder = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

func IsLocalSkill(name string) bool {
	return strings.HasPrefix(name, "local:") || strings.HasPrefix(name, "workspace:")
}

// Home skills can be links to system packages. A checked-out workspace must
// never use a link to redirect discovery to files outside the workspace.
func skillSource(paths *config.Paths, source string) (*os.Root, error) {
	if source == "local" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		return os.OpenRoot(filepath.Join(home, ".agents", "skills"))
	}
	ws, err := os.OpenRoot(paths.WorkspaceDir())
	if err != nil {
		return nil, err
	}
	defer ws.Close()
	return ws.OpenRoot(filepath.Join(".agents", "skills"))
}

func openSkill(source string, root *os.Root, name string) (*os.Root, error) {
	if !skillFolder.MatchString(name) {
		return nil, fs.ErrInvalid
	}
	if source == "local" {
		return os.OpenRoot(filepath.Join(root.Name(), name))
	}
	return root.OpenRoot(name)
}

func skillMarkdown(dir *os.Root, file string, limit int64) ([]byte, error) {
	if !fs.ValidPath(file) || strings.ContainsAny(file, "\\:") || !strings.HasSuffix(file, ".md") {
		return nil, fs.ErrInvalid
	}
	info, err := dir.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > localSkillLimit {
		return nil, fs.ErrInvalid
	}
	f, err := dir.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil || len(b) > localSkillLimit {
		return nil, fs.ErrInvalid
	}
	return b, nil
}

func skillSummary(data []byte) string {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		return ""
	}
	header, _, ok := bytes.Cut(data[4:], []byte("\n---"))
	var meta struct{ Description string }
	if !ok || yaml.Unmarshal(header, &meta) != nil {
		return ""
	}
	text := strings.Join(strings.Fields(meta.Description), " ")
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, text)
	if chars := []rune(text); len(chars) > 240 {
		text = string(chars[:240]) + "…"
	}
	return text
}

func localSkillCatalog(paths *config.Paths) []string {
	var lines []string
	for _, source := range []string{"local", "workspace"} {
		root, err := skillSource(paths, source)
		if err != nil {
			continue
		}
		entries, _ := fs.ReadDir(root.FS(), ".")
		count := 0
		for _, entry := range entries {
			name := entry.Name()
			dir, err := openSkill(source, root, name)
			if err != nil {
				continue
			}
			header, err := skillMarkdown(dir, "SKILL.md", 4096)
			dir.Close()
			if err != nil {
				continue
			}
			line := source + ":" + name
			if desc := skillSummary(header); desc != "" {
				line += " — " + desc
			}
			lines = append(lines, line)
			count++
			if count == 128 {
				break
			}
		}
		root.Close()
	}
	return lines
}

// ReadLocalSkill accepts the catalog ID or ID/relative/path.md. No paths
// from the model are resolved outside the selected skill directory.
func ReadLocalSkill(paths *config.Paths, agent config.AgentConfig, id string) string {
	unavailable := i18n.T("local_skill_unavailable", "Local playbook unavailable or invalid.")
	if !agent.LocalSkills || !IsLocalSkill(id) {
		return unavailable
	}
	source, rest, _ := strings.Cut(id, ":")
	name, file, ref := strings.Cut(rest, "/")
	root, err := skillSource(paths, source)
	if err != nil {
		return unavailable
	}
	defer root.Close()
	dir, err := openSkill(source, root, name)
	if err != nil {
		return unavailable
	}
	defer dir.Close()
	if ref {
		if _, err = skillMarkdown(dir, "SKILL.md", 1); err != nil {
			return unavailable
		}
	} else {
		file = "SKILL.md"
	}
	b, err := skillMarkdown(dir, file, localSkillLimit+1)
	if err != nil || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return unavailable
	}
	return string(b)
}
