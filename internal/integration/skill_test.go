package integration_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func skillText(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "skills", "backup-hub", file))
	must(t, err)
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// Compare the skill's table with tools/list over MCP, not a second registry.
// A mention in prose must not mask a missing row or a changed argument.
func checkSkillTools(t *testing.T, tools []*mcp.Tool) {
	t.Helper()
	_, table, ok := strings.Cut(skillText(t, "SKILL.md"), "\n| MCP |")
	if !ok {
		t.Fatal("SKILL.md: MCP table missing")
	}
	table, _, _ = strings.Cut(table, "\n\n")
	rows := make(map[string][]string)
	for i, line := range strings.Split(table, "\n") {
		if i < 2 { // header and separator
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) != 5 || strings.TrimSpace(cols[3]) == "" {
			t.Fatalf("SKILL.md: expected MCP, arguments and CLI columns: %s", line)
		}
		name := strings.Trim(cols[1], " `")
		if _, exists := rows[name]; exists {
			t.Fatalf("SKILL.md: duplicate tool %s", name)
		}
		args := strings.Trim(cols[2], " `")
		if args == "{}" {
			args = ""
		}
		rows[name] = strings.Fields(args)
	}
	for _, tool := range tools {
		got, ok := rows[tool.Name]
		if !ok {
			t.Errorf("SKILL.md: missing MCP tool %s", tool.Name)
			continue
		}
		delete(rows, tool.Name)
		var schema struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
		b, err := json.Marshal(tool.InputSchema)
		must(t, err)
		must(t, json.Unmarshal(b, &schema))
		var want []string
		for field := range schema.Properties {
			if !slices.Contains(schema.Required, field) {
				field += "?"
			}
			want = append(want, field)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("SKILL.md: %s arguments %v; MCP schema requires %v", tool.Name, got, want)
		}
	}
	for name := range rows {
		t.Errorf("SKILL.md: unknown MCP tool %s", name)
	}
}

// The installed skill must work without a checkout. Keep its self-contained
// JSON examples identical to the declarations exercised by integration tests.
func TestAgentSkillExamples(t *testing.T) {
	for file, examples := range map[string][]string{
		"SKILL.md":                {"documents.json"},
		"references/retention.md": {"s3-only.json", "gfs-three-workers.json"},
	} {
		t.Run(file, func(t *testing.T) {
			blocks := strings.Split(skillText(t, file), "```json\n")[1:]
			if len(blocks) != len(examples) {
				t.Fatalf("expected %d example(s), got %d", len(examples), len(blocks))
			}
			for i, name := range examples {
				snippet, _, ok := strings.Cut(blocks[i], "\n```")
				if !ok {
					t.Fatalf("unclosed example %s", name)
				}
				b, err := os.ReadFile(filepath.Join("..", "..", "examples", name))
				must(t, err)
				var got, want any
				must(t, json.Unmarshal([]byte(snippet), &got))
				must(t, json.Unmarshal(b, &want))
				if !reflect.DeepEqual(got, want) {
					t.Errorf("example does not match examples/%s", name)
				}
			}
		})
	}
}
