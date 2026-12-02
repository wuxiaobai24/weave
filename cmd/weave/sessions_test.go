package main

import (
	"encoding/json"
	"testing"

	"github.com/wuxiaobai24/weave"
)

func TestSessionsCommandFiltersAndPaginates(t *testing.T) {
	dir := t.TempDir()
	db, err := weave.Open(weave.DbPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO sessions (id, machine, harness, started_at, title) VALUES
		(1, 'desk', 'pi', '2026-01-02T00:00:00.000000Z', 'earlier'),
		(2, 'desk', 'pi', '2026-01-03T00:00:00.000000Z', 'later'),
		(3, 'desk', 'pi', '2026-01-01T00:00:00.000000Z', 'before filter'),
		(4, 'other', 'pi', '2026-01-03T00:00:00.000000Z', 'other machine'),
		(5, 'desk', 'codex', '2026-01-03T00:00:00.000000Z', 'other harness')`)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	output := runCmdOutput(t, func() error {
		return cmdSessions([]string{"--machine", "desk", "--harness", "pi", "--since", "2026-01-02T00:00:00Z",
			"--limit", "1", "--offset", "1", "--json", "--data", dir})
	})
	var result struct {
		Total    int                    `json:"total"`
		Sessions []weave.SessionSummary `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 2 || len(result.Sessions) != 1 || result.Sessions[0].ID != 1 {
		t.Fatalf("unexpected session list: %s", output)
	}
}
