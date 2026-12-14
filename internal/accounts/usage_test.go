package accounts

import "testing"

// TestJoinUsage: a credential file joins by its name, and a config-sourced
// upstream joins by its openai-compatibility entry name.
func TestJoinUsage(t *testing.T) {
	snap := Snapshot{Accounts: []Account{
		{ID: "claude:a@example.com", Provider: "claude", fileName: "claude-1.json"},
		{ID: "openscale:account", Provider: "openscale"},
	}}
	byHandle := map[string]AccountKeys{
		"claude-1.json": {Requests: 7, Keys: []KeyUsage{{Machine: "a"}}},
		"openai-compatibility:openscale:00000000":  {Requests: 3, Keys: []KeyUsage{{Machine: "b"}}},
		"openai-compatibility:openscale:11111111":  {Requests: 2, Keys: []KeyUsage{{Machine: "c"}}},
		"openai-compatibility:openrouter:22222222": {Requests: 9, Keys: []KeyUsage{{Machine: "d"}}},
	}
	got := JoinUsage(snap, byHandle)
	if got["claude:a@example.com"].Requests != 7 {
		t.Errorf("claude joined %d requests, want 7", got["claude:a@example.com"].Requests)
	}
	if got["openscale:account"].Requests != 5 {
		t.Errorf("openscale joined %d requests, want both entries' 5", got["openscale:account"].Requests)
	}
	if len(got["openscale:account"].Keys) != 2 {
		t.Errorf("openscale joined %d keys, want 2", len(got["openscale:account"].Keys))
	}
}
