package npmlock

import (
	"context"
	"testing"
)

// FuzzPackageLockParse fuzzes package-lock.json parsing for panics and crashes.
func FuzzPackageLockParse(f *testing.F) {
	seeds := []string{
		`{"lockfileVersion":3,"packages":{"":{"dependencies":{"a":"1"}},"node_modules/a":{"version":"1.0.0"}}}`,
		"{\n  \"lockfileVersion\": 3,\n  \"packages\": {\n    \"node_modules/a\": {\n      \"version\": \"1.0.0\"\n    }\n  }\n}\n",
		`{"lockfileVersion":2,"packages":{"node_modules/@s/a":{"resolved":"x","link":true}}}`,
		`{"lockfileVersion":3,"packages":{"node_modules/":{"version":"1"},"node_modules/@":{"version":"1"}}}`,
		`{"lockfileVersion":1,"dependencies":{}}`,
		`{"lockfileVersion":3,"packages":null}`,
		`{`,
		``,
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	p := &Parser{}
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = p.Parse(context.Background(), data)
	})
}
