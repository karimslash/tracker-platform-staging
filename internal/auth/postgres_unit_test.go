package auth

import (
	"errors"
	"testing"
	"time"
)

// The stored form of a session token must not be the token: a copy of the database is not a
// set of logins.
func TestHashTokenHidesTheToken(t *testing.T) {
	tok := "0123456789abcdef"
	h := HashToken(tok)
	if h == tok {
		t.Fatal("the stored form equals the token")
	}
	if len(h) != 64 {
		t.Fatalf("hash length = %d, want 64 hex characters", len(h))
	}
	if HashToken(tok) != h {
		t.Fatal("hashing the same token twice gave two answers")
	}
	if HashToken("other") == h {
		t.Fatal("two different tokens hash the same")
	}
}

// A handle that has no database yet must say "not ready", never "no such user": the second
// answer is a false statement about a real person's account.
func TestLazySaysNotReadyBeforeItIsFilled(t *testing.T) {
	l := NewLazy()
	if l.Ready() {
		t.Fatal("a fresh handle reports ready")
	}
	if _, err := l.UserByUsername("anyone"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("UserByUsername error = %v, want ErrNotReady", err)
	}
	if _, err := l.CreateSession("u1", time.Hour); !errors.Is(err, ErrNotReady) {
		t.Fatalf("CreateSession error = %v, want ErrNotReady", err)
	}
	if _, err := l.SessionUser("tok"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("SessionUser error = %v, want ErrNotReady", err)
	}
	if err := l.DeleteSession("tok"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("DeleteSession error = %v, want ErrNotReady", err)
	}
}

func TestLazyDelegatesOnceFilled(t *testing.T) {
	users := []*User{{ID: "u1", Username: "someone", Role: RoleViewer, Salt: "s", Hash: "h", Iterations: 1000}}
	mem := NewMemory(users)
	l := NewLazy()
	l.Set(mem)
	if !l.Ready() {
		t.Fatal("a filled handle reports not ready")
	}
	u, err := l.UserByUsername("someone")
	if err != nil || u.ID != "u1" {
		t.Fatalf("UserByUsername = %v, %v", u, err)
	}
	s, err := l.CreateSession("u1", time.Hour)
	if err != nil || s.Token == "" {
		t.Fatalf("CreateSession = %v, %v", s, err)
	}
	got, err := l.SessionUser(s.Token)
	if err != nil || got.ID != "u1" {
		t.Fatalf("SessionUser = %v, %v", got, err)
	}
	if err := l.DeleteSession(s.Token); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := l.SessionUser(s.Token); err == nil {
		t.Fatal("a deleted session still resolves")
	}
}
