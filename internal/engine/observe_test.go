package engine

import (
	"strings"
	"testing"

	"github.com/kravtandr/backup-hub/internal/model"
)

func TestProgressJSON(t *testing.T) {
	var got []model.Progress
	w := progressWriter{id: "id", report: func(p model.Progress) { got = append(got, p) }}
	for _, part := range []string{strings.Repeat("?", 70000) + "\n", `{"message_type":"status","percent_done":`, `0.5,"bytes_done":16,"total_bytes":32,"seconds_elapsed":2,"seconds_remaining":2,"current_files":["private"]}` + "\n{}\n"} {
		w.Write([]byte(part))
	}
	if len(got) != 1 || got[0].Percent != 50 || got[0].BytesPerSecond != 8 || got[0].SecondsRemaining != 2 || got[0].RunID != "id" {
		t.Fatal(got)
	}
}
