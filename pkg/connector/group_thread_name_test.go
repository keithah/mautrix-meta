package connector

import "testing"

func TestFormatGroupThreadName(t *testing.T) {
	if got := formatGroupThreadName([]string{"John MacMurray", "Jason Darley"}); got != "Jason Darley, John MacMurray" {
		t.Fatalf("got %q", got)
	}
	got := formatGroupThreadName([]string{"f", "a", "e", "b", "d", "c"})
	if got != "a, b, c, d, e +1" {
		t.Fatalf("cap got %q", got)
	}
}
