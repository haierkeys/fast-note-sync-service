package app

import "testing"

func TestBroadcastRecipientScope(t *testing.T) {
	c := &WebsocketClient{Vaults: "alpha,beta", Scope: "p:ws c:* f:note_r"}
	if c.canReceiveBroadcast("alpha", "NoteSyncModify") {
		t.Fatal("anonymous recipient")
	}
	c.User = &UserEntity{}
	for _, tc := range []struct {
		vault, action string
		want          bool
	}{
		{"alpha", "NoteSyncModify", true}, {"beta", "FolderSyncDelete", true}, {"alpha", "ShareSyncRefresh", true},
		{"other", "NoteSyncModify", false}, {"beta", "FileSyncModify", false}, {"alpha", "SettingSyncModify", false},
	} {
		if got := c.canReceiveBroadcast(tc.vault, tc.action); got != tc.want {
			t.Errorf("%s %s: got %v", tc.vault, tc.action, got)
		}
	}
}
