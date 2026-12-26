package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestTransactions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Open(p); err == nil {
		other.Close()
		t.Fatal("duplicate owner")
	}
	if err := db.Within(func(tx *Tx) error {
		tx.Put("items", "a/1", 1)
		tx.Put("items", "a/2", 2)
		tx.Put("items", "aa/1", 3)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Within(func(tx *Tx) error { tx.Delete("items", "a/1"); return errors.New("abort") }); err == nil {
		t.Fatal("abort lost")
	}
	if err := db.Within(func(tx *Tx) error { tx.Put("items", "a/3", 3); tx.Put("bad", "x", make(chan int)); return nil }); err == nil {
		t.Fatal("encode failure ignored")
	}
	db.Close()
	db, err = Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Within(func(tx *Tx) error {
		v := List[int](tx, "items", "a/")
		if len(v) != 2 || v[0] != 1 || v[1] != 2 {
			t.Fatalf("bad data %v", v)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
