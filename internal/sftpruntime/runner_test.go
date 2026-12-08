package sftpruntime

import (
	"slices"
	"testing"
)

func TestWithUTF8LocaleEnsuresUTF8AndPreservesValidLocales(t *testing.T) {
	wantDefault := "LC_CTYPE=" + defaultUTF8Locale()
	cases := []struct {
		name string
		env  []string
		want []string
	}{
		{
			name: "empty env",
			env:  []string{},
			want: []string{wantDefault},
		},
		{
			name: "launchd env without locale",
			env:  []string{"PATH=/usr/bin:/bin", "HOME=/Users/me"},
			want: []string{"PATH=/usr/bin:/bin", "HOME=/Users/me", wantDefault},
		},
		{
			name: "LANG=C",
			env:  []string{"PATH=/usr/bin", "LANG=C"},
			want: []string{"PATH=/usr/bin", "LANG=C", wantDefault},
		},
		{
			name: "LC_CTYPE=POSIX",
			env:  []string{"PATH=/usr/bin", "LC_CTYPE=POSIX"},
			want: []string{"PATH=/usr/bin", wantDefault},
		},
		{
			name: "LC_ALL=C stripped so LC_CTYPE takes effect",
			env:  []string{"PATH=/usr/bin", "LC_ALL=C"},
			want: []string{"PATH=/usr/bin", wantDefault},
		},
		{
			name: "LC_ALL=POSIX with LANG=C",
			env:  []string{"PATH=/usr/bin", "LC_ALL=POSIX", "LANG=C"},
			want: []string{"PATH=/usr/bin", "LANG=C", wantDefault},
		},
		{
			name: "LC_CTYPE=C overrides LANG=en_US.UTF-8",
			env:  []string{"PATH=/usr/bin", "LANG=en_US.UTF-8", "LC_CTYPE=C"},
			want: []string{"PATH=/usr/bin", "LANG=en_US.UTF-8", wantDefault},
		},
		{
			name: "already-set LANG=en_US.UTF-8 preserved",
			env:  []string{"PATH=/usr/bin", "LANG=en_US.UTF-8"},
			want: []string{"PATH=/usr/bin", "LANG=en_US.UTF-8"},
		},
		{
			name: "already-set LANG=C.utf8 preserved",
			env:  []string{"PATH=/usr/bin", "LANG=C.utf8"},
			want: []string{"PATH=/usr/bin", "LANG=C.utf8"},
		},
		{
			name: "LC_CTYPE=UTF-8 beats LANG=C",
			env:  []string{"PATH=/usr/bin", "LANG=C", "LC_CTYPE=UTF-8"},
			want: []string{"PATH=/usr/bin", "LANG=C", "LC_CTYPE=UTF-8"},
		},
		{
			name: "LC_ALL=en_US.UTF-8 beats LC_CTYPE=C",
			env:  []string{"PATH=/usr/bin", "LC_ALL=en_US.UTF-8", "LC_CTYPE=C"},
			want: []string{"PATH=/usr/bin", "LC_ALL=en_US.UTF-8", "LC_CTYPE=C"},
		},
		{
			name: "empty LC_ALL falls through to LANG=en_US.UTF-8",
			env:  []string{"PATH=/usr/bin", "LC_ALL=", "LANG=en_US.UTF-8"},
			want: []string{"PATH=/usr/bin", "LC_ALL=", "LANG=en_US.UTF-8"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := append([]string{}, tc.env...)
			got := withUTF8Locale(tc.env)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("withUTF8Locale(%v) = %v, want %v", tc.env, got, tc.want)
			}
			if !slices.Equal(tc.env, orig) {
				t.Fatalf("input slice mutated: got %v, want %v", tc.env, orig)
			}
		})
	}
}

func TestNewOSRunnerAppliesUTF8Locale(t *testing.T) {
	wantDefault := "LC_CTYPE=" + defaultUTF8Locale()
	input := []string{"PATH=/usr/bin", "LANG=C"}
	r := NewOSRunner(input)
	want := []string{"PATH=/usr/bin", "LANG=C", wantDefault}
	if !slices.Equal(r.environment, want) {
		t.Fatalf("NewOSRunner(%v).environment = %v, want %v", input, r.environment, want)
	}
	if len(input) != 2 || input[0] != "PATH=/usr/bin" || input[1] != "LANG=C" {
		t.Fatalf("caller slice mutated: %v", input)
	}
	utf8Input := []string{"PATH=/usr/bin", "LANG=en_US.UTF-8"}
	r2 := NewOSRunner(utf8Input)
	if !slices.Equal(r2.environment, utf8Input) {
		t.Fatalf("NewOSRunner(%v).environment = %v, want %v", utf8Input, r2.environment, utf8Input)
	}
}
