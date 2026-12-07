package download

import "testing"

func TestIsSafePathSegment(t *testing.T) {
	safe := []string{"gopeed", "my-extension", "my_extension", "ext.v2", "扩展", "a1"}
	unsafe := []string{
		"",
		".",
		"..",
		"../../tmp/pwned",
		"a/b",
		`a\b`,
		"a b",
		".hidden",
		"a\x00b",
		"a:b",
	}
	for _, s := range safe {
		if !isSafePathSegment(s) {
			t.Fatalf("%q must be accepted", s)
		}
	}
	for _, s := range unsafe {
		if isSafePathSegment(s) {
			t.Fatalf("%q must be rejected", s)
		}
	}
}

func TestIsSafeRelativePath(t *testing.T) {
	safe := []string{"index.js", "scripts/main.js", "./index.js", "a/b/c.js"}
	unsafe := []string{
		"",
		".",
		"..",
		"../index.js",
		"a/../../index.js",
		"/etc/passwd",
		`a\b.js`,
	}
	for _, p := range safe {
		if !isSafeRelativePath(p) {
			t.Fatalf("%q must be accepted", p)
		}
	}
	for _, p := range unsafe {
		if isSafeRelativePath(p) {
			t.Fatalf("%q must be rejected", p)
		}
	}
}

func TestIsSafeExtensionIdentity(t *testing.T) {
	safe := []string{"name", "author@name", "gopeed-lab@my-extension"}
	unsafe := []string{
		"",
		"..",
		"../pwned@evil",
		"../../../../tmp/pwned@evil",
		"a@b@c",
		"/absolute@name",
	}
	for _, id := range safe {
		if !isSafeExtensionIdentity(id) {
			t.Fatalf("%q must be accepted", id)
		}
	}
	for _, id := range unsafe {
		if isSafeExtensionIdentity(id) {
			t.Fatalf("%q must be rejected", id)
		}
	}
}

// TestExtensionValidateRejectsTraversal makes sure a manifest from a remote
// repository cannot choose an installation directory outside of the
// extensions folder.
func TestExtensionValidateRejectsTraversal(t *testing.T) {
	tests := []struct {
		name    string
		ext     Extension
		wantErr bool
	}{
		{
			name: "normal extension",
			ext:  Extension{Name: "my-extension", Author: "gopeed-lab", Title: "My Extension", Version: "1.0.0"},
		},
		{
			name:    "traversal in the author",
			ext:     Extension{Name: "evil", Author: "../../../../tmp/pwned", Title: "Evil", Version: "1.0.0"},
			wantErr: true,
		},
		{
			name:    "traversal in the name",
			ext:     Extension{Name: "../../evil", Title: "Evil", Version: "1.0.0"},
			wantErr: true,
		},
		{
			name:    "separator in the name",
			ext:     Extension{Name: "a/b", Title: "Evil", Version: "1.0.0"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.ext.validate()
			if tt.wantErr && err == nil {
				t.Fatal("expected the manifest to be rejected")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.wantErr {
				// The identity must not be able to escape the extensions
				// directory.
				if !isSafeExtensionIdentity(tt.ext.buildIdentity()) {
					t.Fatalf("identity %q is not safe", tt.ext.buildIdentity())
				}
			}
		})
	}
}

func TestExtensionValidateRejectsScriptEntryTraversal(t *testing.T) {
	ext := Extension{
		Name:    "my-extension",
		Title:   "My Extension",
		Version: "1.0.0",
		Scripts: []*Script{{Event: "onDone", Entry: "../../../etc/passwd"}},
	}
	if err := ext.validate(); err == nil {
		t.Fatal("expected a script entry that escapes the extension directory to be rejected")
	}
}
