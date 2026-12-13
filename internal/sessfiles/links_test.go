package sessfiles

import (
	"os"
	"testing"
)

func TestEnsureLinkStablePersistedAndRemoved(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "s1")

	tok, err := s.Commit(LinkRecord{Blob: "000001-01-a.png", Name: "a.png", ContentType: "image/png"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) != 22 {
		t.Fatalf("token should be 22 base64url chars, got %d: %q", len(tok), tok)
	}
	// Same file → same token (stable across rebuilds).
	if again, err := s.Commit(LinkRecord{Blob: "000001-01-a.png", Name: "a.png", ContentType: "image/png"}); err != nil || again != tok {
		t.Fatalf("the token must be stable: %q vs %q (err %v)", again, tok, err)
	}
	// A fresh Store (a restart) reads the SAME token + metadata from links.json.
	links, err := Open("user:alice", "s1").Links()
	if err != nil {
		t.Fatal(err)
	}
	if e := links["000001-01-a.png"]; e.Token != tok || e.Name != "a.png" || e.ContentType != "image/png" {
		t.Fatalf("link not persisted correctly: %+v", e)
	}
	// A different file gets a distinct token.
	if other, err := s.Commit(LinkRecord{Blob: "000001-01-b.png", Name: "b.png", ContentType: "image/png"}); err != nil || other == tok {
		t.Fatalf("distinct files must get distinct tokens: %q vs %q (err %v)", other, tok, err)
	}
	// After Remove, Commit refuses (no resurrection) and the file is gone with the dir.
	if err := s.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(LinkRecord{Blob: "000001-01-c.png", Name: "c.png", ContentType: "image/png"}); err != ErrRemoved {
		t.Fatalf("Commit after Remove = %v, want ErrRemoved", err)
	}
	if _, err := os.Stat(s.linksPath()); !os.IsNotExist(err) {
		t.Fatalf("links.json must be removed with the session dir: %v", err)
	}
}

// A link's first outcome is final: text is never published, a published link never becomes text.
func TestLinkOutcomeIsFinal(t *testing.T) {
	t.Setenv("KLAX_DATA_DIR", t.TempDir())
	s := Open("user:alice", "s1")
	if err := s.MarkUnpublished("1:/w/a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Commit(LinkRecord{Blob: "000001-01-a.txt", Name: "a.txt", Source: "1:/w/a.txt"}); err != ErrUnpublished {
		t.Fatalf("commit over recorded text: err=%v", err)
	}
	if stored, ok := s.SourceStored("1:/w/a.txt"); !ok || stored != "" {
		t.Fatalf("recorded text: %q %v", stored, ok)
	}
	if _, err := s.Commit(LinkRecord{Blob: "000001-01-b.txt", Name: "b.txt", Source: "1:/w/b.txt"}); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkUnpublished("1:/w/b.txt"); err != ErrPublished {
		t.Fatalf("text over a published link: err=%v", err)
	}
}
