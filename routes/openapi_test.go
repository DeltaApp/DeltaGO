package routes

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"deltaapp.net/server/internal/app"
)

// Every route the server registers must be in openapi.yaml, and the other way round.
func TestOpenAPIListsEveryRoute(t *testing.T) {
	raw, err := os.ReadFile("../openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	GetRoutes(r, &app.Deps{})

	param := regexp.MustCompile(`:(\w+)`)
	got := map[string]bool{}
	for _, ro := range r.Routes() {
		p := ro.Path
		// static files are not part of the API description
		if strings.HasPrefix(p, "/images") {
			continue
		}
		// the spec lists paths relative to its server URL, which ends in /v1
		p = strings.TrimPrefix(p, "/v1")
		got[strings.ToLower(ro.Method)+" "+param.ReplaceAllString(p, "{$1}")] = true
	}
	// The file is plain block YAML: inside "paths:", paths sit at two spaces of
	// indent and their methods at four. No YAML library is needed to list them.
	want := map[string]bool{}
	pathLine := regexp.MustCompile(`^  (/\S*):\s*$`)
	methodLine := regexp.MustCompile(`^    (get|post|put|patch|delete):\s*$`)
	inPaths, cur := false, ""
	for _, line := range strings.Split(string(raw), "\n") {
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && line[0] != ' ' && line[0] != '#':
			inPaths = false
		case inPaths:
			if m := pathLine.FindStringSubmatch(line); m != nil {
				cur = m[1]
			} else if m := methodLine.FindStringSubmatch(line); m != nil && cur != "" {
				want[m[1]+" "+cur] = true
			}
		}
	}
	// GET /users/@me is served by GET /users/:userId, which special-cases "@me",
	// but the spec documents it separately because its answer differs.
	delete(want, "get /users/@me")
	if len(want) < 20 {
		t.Fatalf("parsed only %d operations from openapi.yaml", len(want))
	}

	var missing, extra []string
	for k := range got {
		if !want[k] {
			missing = append(missing, k)
		}
	}
	for k := range want {
		if !got[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("routes missing from openapi.yaml: %v", missing)
	}
	if len(extra) > 0 {
		t.Errorf("openapi.yaml documents routes that do not exist: %v", extra)
	}
}
