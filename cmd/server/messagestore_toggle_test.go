package main

import (
	"context"
	"testing"
)

// Com WACALLS_STORE_MESSAGES=0 saveMessage não toca no banco (db nil: se tocasse, panicaria).
func TestSaveMessageDisabledSkipsDB(t *testing.T) {
	t.Setenv("WACALLS_STORE_MESSAGES", "0")
	s := &sessionStore{}
	if err := s.saveMessage(context.Background(), "s", storedMessage{ChatJID: "c", MsgID: "m"}); err != nil {
		t.Fatalf("err = %v", err)
	}
}

func TestStoreMessagesEnabledDefault(t *testing.T) {
	t.Setenv("WACALLS_STORE_MESSAGES", "")
	if !storeMessagesEnabled() {
		t.Fatal("padrão deve gravar (upstream)")
	}
	t.Setenv("WACALLS_STORE_MESSAGES", "0")
	if storeMessagesEnabled() {
		t.Fatal("0 deve desligar")
	}
}
