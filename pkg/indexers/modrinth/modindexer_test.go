package modrinth

import (
	"testing"
)

func TestModrinthVersionConversionKeepsOnlyRequiredDependencies(t *testing.T) {
	required, emptyType, optional, incompatible := "required-project", "legacy-required", "optional-project", "incompatible-project"
	v := &Version{Dependencies: []Dependency{
		{ProjectID: &required, DependencyType: "required"},
		{ProjectID: &emptyType, DependencyType: ""},
		{ProjectID: &optional, DependencyType: "optional"},
		{ProjectID: &incompatible, DependencyType: "incompatible"},
		{DependencyType: "required"},
	}}
	got := modrinthVersionToModVersion(v)
	if len(got.Dependencies) != 2 || got.Dependencies[0] != required || got.Dependencies[1] != emptyType {
		t.Fatalf("dependencies = %v, want required dependencies only", got.Dependencies)
	}
}
