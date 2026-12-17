package analysis

import "testing"

func TestObserveExistence(t *testing.T) {
	t.Parallel()
	const npm = ExistenceSourceNpm
	tests := []struct {
		name     string
		observed []ExistenceStatus
		want     *Existence
	}{
		{"nothing observed", nil, nil},
		{"unrecognized status ignored", []ExistenceStatus{"maybe"}, nil},
		{"unknown alone", []ExistenceStatus{ExistenceUnknown}, &Existence{Status: ExistenceUnknown, Source: npm}},
		{"not_found beats a later unknown", []ExistenceStatus{ExistenceNotFound, ExistenceUnknown}, &Existence{Status: ExistenceNotFound, Source: npm}},
		{"not_found beats an earlier unknown", []ExistenceStatus{ExistenceUnknown, ExistenceNotFound}, &Existence{Status: ExistenceNotFound, Source: npm}},
		{"found beats an earlier not_found", []ExistenceStatus{ExistenceNotFound, ExistenceFound}, &Existence{Status: ExistenceFound, Source: npm}},
		{"found beats a later not_found", []ExistenceStatus{ExistenceFound, ExistenceNotFound}, &Existence{Status: ExistenceFound, Source: npm}},
		{"found beats a later unknown", []ExistenceStatus{ExistenceFound, ExistenceUnknown}, &Existence{Status: ExistenceFound, Source: npm}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := &Analysis{}
			for _, s := range tc.observed {
				a.ObserveExistence(s, npm)
			}
			if (a.Existence == nil) != (tc.want == nil) || (a.Existence != nil && *a.Existence != *tc.want) {
				t.Errorf("Existence = %+v, want %+v", a.Existence, tc.want)
			}
		})
	}
	var nilAnalysis *Analysis
	nilAnalysis.ObserveExistence(ExistenceFound, npm) // must not panic
}

func TestObserveExistence_KeepsSourceOfWinningAnswer(t *testing.T) {
	t.Parallel()
	a := &Analysis{}
	a.ObserveExistence(ExistenceUnknown, ExistenceSourceNpm)
	a.ObserveExistence(ExistenceFound, ExistenceSourcePyPI)
	want := Existence{Status: ExistenceFound, Source: ExistenceSourcePyPI}
	if a.Existence == nil || *a.Existence != want {
		t.Errorf("Existence = %+v, want %+v", a.Existence, want)
	}
}
