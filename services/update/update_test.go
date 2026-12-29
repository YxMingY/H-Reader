package update

import (
	"strings"
	"testing"
)

func TestRelease(t *testing.T) {
	beta, err := Parse("1.5.1-beta.2", "301")
	if err != nil {
		t.Fatal(err)
	}
	stable, err := Parse("1.5.1", "302")
	if err != nil {
		t.Fatal(err)
	}
	old := Release{Build: 300, Channel: "stable"}
	if beta.NewerThan(old, false) || !beta.NewerThan(old, true) || !stable.NewerThan(beta, false) || beta.NewerThan(stable, true) || stable.NewerThan(stable, true) {
		t.Fatal("channel or ordering")
	}
	for _, v := range []string{"", "v1.2.3", "1.2.3-", "1.2.3-beta..1", "65536.0.1"} {
		if _, err := Parse(v, "1"); err == nil {
			t.Error(v)
		}
	}
	for _, n := range []string{"0", "-1", "65536", "01"} {
		if _, err := Parse("1.0.0", n); err == nil {
			t.Error(n)
		}
	}
}

func TestArtifact(t *testing.T) {
	n, d, err := Digest(strings.NewReader("data"))
	if err != nil {
		t.Fatal(err)
	}
	a := Artifact{Size: n, SHA256: d}
	for _, s := range []string{"data", "Data", "dat", "data!"} {
		if (a.Verify(strings.NewReader(s)) == nil) != (s == "data") {
			t.Error(s)
		}
	}
}
