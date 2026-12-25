package plane

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestImportPlaneVisibility(t *testing.T) {
	e := newIssueEnv(t)
	e.fake = loadFixture(t, filepath.Join("testdata", "plane-visibility"))
	e.client = newTestClient(t, e.fake, newFakeClock())

	dry, err := Run(context.Background(), RunOptions{
		Client: e.client, Pool: e.pool, Store: e.store, MaxUpload: e.maxUpload, Actor: e.users.Owner,
		URL: "http://plane.example.invalid", Workspace: fakeWorkspace, DryRun: true, Now: e.clock,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	r := e.mustRunAll(t)

	for key, want := range map[string]string{"SEC": "private", "PUB": "workspace", "MIS": "private"} {
		var got string
		err := e.pool.QueryRow(context.Background(), `SELECT visibility FROM projects WHERE key = $1`, key).Scan(&got)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got != want {
			t.Errorf("%s visibility = %q, want %q", key, got, want)
		}
	}
	lines := map[*Report]string{
		dry: "1 project would be imported as private because Plane did not report its visibility: MIS",
		r:   "1 project imported as private because Plane did not report its visibility: MIS",
	}
	for name, rep := range map[string]*Report{"dry run": dry, "run": r} {
		if want := []string{"MIS"}; !slices.Equal(rep.VisibilityUnreported, want) {
			t.Errorf("%s: unreported = %v, want %v", name, rep.VisibilityUnreported, want)
		}
		if text := reportText(t, rep); !strings.Contains(text, lines[rep]+"\n") {
			t.Errorf("%s: summary lacks %q:\n%s", name, lines[rep], text)
		}
	}

	// A later run creates no project, so it has nothing to say.
	again := e.mustRunAll(t)
	if len(again.VisibilityUnreported) != 0 {
		t.Errorf("re-run: unreported = %v, want none", again.VisibilityUnreported)
	}
	if len(again.SecretVisible) != 0 {
		t.Errorf("re-run: secret visible = %v, want none", again.SecretVisible)
	}
	if text := reportText(t, again); strings.Contains(text, "visib") {
		t.Errorf("re-run summary mentions visibility:\n%s", text)
	}
}

func TestImportPlaneSecretVisibleOnRerun(t *testing.T) {
	e := newIssueEnv(t)
	e.fake = loadFixture(t, filepath.Join("testdata", "plane-visibility"))
	e.client = newTestClient(t, e.fake, newFakeClock())
	e.mustRunAll(t)
	if _, err := e.pool.Exec(context.Background(), `UPDATE projects SET visibility = 'workspace'`); err != nil {
		t.Fatal(err)
	}

	dry, err := Run(context.Background(), RunOptions{
		Client: e.client, Pool: e.pool, Store: e.store, MaxUpload: e.maxUpload, Actor: e.users.Owner,
		URL: "http://plane.example.invalid", Workspace: fakeWorkspace, DryRun: true, Now: e.clock,
	})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	for name, rep := range map[string]*Report{"dry run": dry, "run": e.mustRunAll(t)} {
		// PUB is public in Plane and Plane says nothing about MIS.
		if want := []string{"SEC"}; !slices.Equal(rep.SecretVisible, want) {
			t.Errorf("%s: secret visible = %v, want %v", name, rep.SecretVisible, want)
		}
		const line = "Secret in Plane, visible to the whole workspace in Yalkos: SEC\n"
		if text := reportText(t, rep); !strings.Contains(text, line) {
			t.Errorf("%s: summary lacks %q:\n%s", name, line, text)
		}
		var b bytes.Buffer
		if err := rep.WriteJSON(&b); err != nil {
			t.Fatal(err)
		}
		var doc struct {
			SecretVisible []string `json:"secretVisible"`
		}
		if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(doc.SecretVisible, []string{"SEC"}) {
			t.Errorf("%s: JSON secretVisible = %v", name, doc.SecretVisible)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM projects WHERE visibility <> 'workspace'`); n != 0 {
		t.Errorf("re-run changed the visibility of %d projects", n)
	}
}

func reportText(t *testing.T, r *Report) string {
	t.Helper()
	var b bytes.Buffer
	if err := r.WriteText(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestProjectVisibility(t *testing.T) {
	for _, tc := range []struct {
		network  string
		want     string
		reported bool
	}{
		{`,"network":0`, "private", true},
		{`,"network":2`, "workspace", true},
		{``, "private", false},
		{`,"network":null`, "private", false},
		{`,"network":1`, "private", false},
		{`,"network":"public"`, "private", false},
	} {
		var p Project
		if err := json.Unmarshal([]byte(`{"id":"p"`+tc.network+`}`), &p); err != nil {
			t.Fatalf("%s: %v", tc.network, err)
		}
		got, reported := p.visibility()
		if string(got) != tc.want || reported != tc.reported {
			t.Errorf("%q: visibility = %q, %v; want %q, %v", tc.network, got, reported, tc.want, tc.reported)
		}
	}
}
