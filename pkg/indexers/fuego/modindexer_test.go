package fuego

import (
	"slices"
	"testing"
	"time"
)

func TestCfFileToModVersion_ReleaseTypeAndLoaders(t *testing.T) {
	file := &File{
		ID:           12345,
		DisplayName:  "example-mod-1.0.0.jar",
		FileName:     "example-mod-1.0.0.jar",
		ReleaseType:  2, // Beta
		FileDate:     time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC),
		GameVersions: []string{"1.20.1", "Fabric", "Quilt"},
		Hashes: []Hash{
			{Algo: 1, Value: "12345678"},
		},
	}
	v := cfFileToModVersion(file, 999)
	if v.ReleaseType != "beta" {
		t.Errorf("expected ReleaseType 'beta', got %q", v.ReleaseType)
	}
	if !slices.Equal(v.Loaders, []string{"fabric", "quilt"}) {
		t.Errorf("expected Loaders ['fabric', 'quilt'], got %v", v.Loaders)
	}
	if !slices.Equal(v.GameVersions, []string{"1.20.1"}) {
		t.Errorf("expected GameVersions ['1.20.1'], got %v", v.GameVersions)
	}

	// Release type 3 -> alpha
	file.ReleaseType = 3
	v = cfFileToModVersion(file, 999)
	if v.ReleaseType != "alpha" {
		t.Errorf("expected ReleaseType 'alpha', got %q", v.ReleaseType)
	}

	// Release type 1 -> release
	file.ReleaseType = 1
	v = cfFileToModVersion(file, 999)
	if v.ReleaseType != "release" {
		t.Errorf("expected ReleaseType 'release', got %q", v.ReleaseType)
	}
}
