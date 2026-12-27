package winx

import "testing"

func TestProtectRoundtrip(t *testing.T) {
	enc, err := Protect("test123-中文")
	if err != nil || len(enc) == 0 {
		t.Fatalf("protect: %v %d", err, len(enc))
	}
	plain, err := Unprotect(enc)
	if err != nil || plain != "test123-中文" {
		t.Fatalf("unprotect: %v %q", err, plain)
	}
}
