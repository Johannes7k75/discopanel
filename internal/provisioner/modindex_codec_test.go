package provisioner

import (
	"os"
	"reflect"
	"testing"
)

func TestPackwizCodecLegacyIDsAndErrors(t *testing.T) {
	for _, tc := range []struct {
		name, doc string
		invalid   bool
	}{
		{"numeric", "[update.curseforge]\nproject-id = 388172\nfile-id = 8893163", false},
		{"strings", "[update.curseforge]\nproject-id = '388172'\nfile-id = '8893163'", false},
		{"invalid id", "[update.curseforge]\nproject-id = true", true},
		{"malformed", "name = \"unterminated", true},
		{"ambiguous", "[update.curseforge]\nproject-id = 1\n[update.modrinth]\nmod-id = 'abc'", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := WriteModMetadata(root, ModMetadata{Slug: "test"}); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(MetadataPath(root, "test"), []byte(tc.doc), 0o600); err != nil {
				t.Fatal(err)
			}
			m, err := ReadModMetadata(root, "test")
			if tc.invalid {
				if err == nil {
					t.Fatal("expected decode error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if m.Platform != "curseforge" || m.ProjectID != "388172" || m.VersionID != "8893163" {
				t.Fatalf("wrong identity: %+v", m)
			}
		})
	}
}

func TestPackwizCodecPreservesExtensionsAndEscaping(t *testing.T) {
	root := t.TempDir()
	want := ModMetadata{Slug: "test", DisplayName: "quotes \" and ' slash \\ newline\nUnicode 🦎", FileName: "test.jar", Platform: "curseforge", ProjectID: "123", VersionID: "456", MCVersions: []string{"26.3", "26.3.1"}, Loaders: []string{"fabric"}, Update: &ModUpdate{Ignored: true, CheckedAtMs: 1791931966008, LatestFileName: "next.jar"}}
	if err := WriteModMetadata(root, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadModMetadata(root, "test")
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != want.DisplayName || !reflect.DeepEqual(got.MCVersions, want.MCVersions) || !reflect.DeepEqual(got.Loaders, want.Loaders) || !reflect.DeepEqual(got.Update, want.Update) {
		t.Fatalf("round trip lost fields: %+v", got)
	}
}
