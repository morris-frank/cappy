package app

import (
	"reflect"
	"testing"
)

func TestNamedByFilerSaysWhoseNamingItIs(t *testing.T) {
	const model = "anthropic/claude-haiku-4.5"
	for _, tc := range []struct {
		name                string
		proposed, confirmed []string
		model               string
		want                FilerNamed
	}{
		{"a live filer's post, nothing proposed", nil, []string{"Robin Ames", "Sam Ode"}, "", FilerNamed{People: []string{"Robin Ames", "Sam Ode"}, Claim: FilerAsserted}},
		{"a model's names confirmed unedited", []string{"Sam Ode", "Robin Ames"}, []string{"Robin Ames", "Sam Ode"}, model, FilerNamed{People: []string{"Robin Ames", "Sam Ode"}, Claim: FilerInferred, Model: model}},
		{"a model's names edited", []string{"Robin Ames"}, []string{"Robin Ames", "Sam Ode"}, model, FilerNamed{People: []string{"Robin Ames", "Sam Ode"}, Claim: FilerAsserted}},
		{"a proposal with no model is no inference", []string{"Robin Ames"}, []string{"Robin Ames"}, "", FilerNamed{People: []string{"Robin Ames"}, Claim: FilerAsserted}},
		{"blanks and repeats dropped", nil, []string{" Robin Ames ", "", "Robin Ames"}, "", FilerNamed{People: []string{"Robin Ames"}, Claim: FilerAsserted}},
		{"nobody named", []string{"Robin Ames"}, nil, model, FilerNamed{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := NamedByFiler(tc.proposed, tc.confirmed, tc.model); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("NamedByFiler() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestOnlyGranularsRecordedOriginIsALabel(t *testing.T) {
	for origin, want := range map[string]string{"granular": "granular", " Granular ": "granular", "teams": "", "": "", "granular-export": ""} {
		if got := FiledOrigin(origin); got != want {
			t.Errorf("FiledOrigin(%q) = %q, want %q", origin, got, want)
		}
	}
}
