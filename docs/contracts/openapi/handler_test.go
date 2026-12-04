package apidocs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"
)

func operationKeys(t *testing.T, document *openapi3.T) map[string][]string {
	t.Helper()
	result := make(map[string][]string)
	for path, item := range document.Paths.Map() {
		for method, operation := range item.Operations() {
			result[method+" "+path] = operation.Tags
		}
	}
	return result
}

func TestEveryOperationTagIsDeclaredAndGroupedByActor(t *testing.T) {
	t.Parallel()

	document, err := openapi3.NewLoader().LoadFromData(Specification())
	if err != nil {
		t.Fatalf("parse embedded OpenAPI contract: %v", err)
	}
	declared := make(map[string]bool)
	for _, tag := range document.Tags {
		declared[tag.Name] = true
	}
	groups, err := GroupSpecifications()
	if err != nil {
		t.Fatalf("build actor views: %v", err)
	}
	grouped := make(map[string]bool)
	for _, group := range groups {
		for _, tag := range group.Tags {
			if !declared[tag] {
				t.Errorf("x-tagGroups %s lists undeclared tag %q", group.Name, tag)
			}
			grouped[tag] = true
		}
	}
	for tag := range declared {
		if !grouped[tag] {
			t.Errorf("tag %q is declared but in no x-tagGroups entry", tag)
		}
	}
	for key, tags := range operationKeys(t, document) {
		if len(tags) == 0 {
			t.Errorf("%s has no tag; add one from an x-tagGroups entry", key)
		}
		for _, tag := range tags {
			if !declared[tag] || !grouped[tag] {
				t.Errorf("%s uses tag %q that is not declared under tags and listed in x-tagGroups", key, tag)
			}
		}
	}
}

func TestActorViewsAreValidAndCoverEveryOperation(t *testing.T) {
	t.Parallel()

	full, err := openapi3.NewLoader().LoadFromData(Specification())
	if err != nil {
		t.Fatalf("parse embedded OpenAPI contract: %v", err)
	}
	fullOperations := operationKeys(t, full)

	groups, err := GroupSpecifications()
	if err != nil {
		t.Fatalf("build actor views: %v", err)
	}
	wantNames := []string{"SuperAdmin", "CPO", "Customers", "Drivers", "System"}
	if len(groups) != len(wantNames) {
		t.Fatalf("got %d actor groups, want %v", len(groups), wantNames)
	}
	covered := make(map[string]bool)
	for index, group := range groups {
		if group.Name != wantNames[index] {
			t.Errorf("group %d is %q, want %q", index, group.Name, wantNames[index])
		}
		view, err := openapi3.NewLoader().LoadFromData(group.Document)
		if err != nil {
			t.Fatalf("parse %s view: %v", group.Name, err)
		}
		if err := view.Validate(context.Background()); err != nil {
			t.Fatalf("validate %s view: %v", group.Name, err)
		}
		inGroup := make(map[string]bool, len(group.Tags))
		for _, tag := range group.Tags {
			inGroup[tag] = true
		}
		viewOperations := operationKeys(t, view)
		if len(viewOperations) != group.Operations || group.Operations == 0 {
			t.Errorf("%s view has %d operations, reported %d", group.Name, len(viewOperations), group.Operations)
		}
		for key, tags := range viewOperations {
			if _, ok := fullOperations[key]; !ok {
				t.Errorf("%s view invents %s", group.Name, key)
			}
			matched := false
			for _, tag := range tags {
				matched = matched || inGroup[tag]
			}
			if !matched {
				t.Errorf("%s view contains %s with tags %v outside the group", group.Name, key, tags)
			}
			covered[key] = true
		}
		for _, tag := range view.Tags {
			if !inGroup[tag.Name] {
				t.Errorf("%s view declares foreign tag %q", group.Name, tag.Name)
			}
		}
		if strings.Contains(string(group.Document), "x-tagGroups") {
			t.Errorf("%s view still carries x-tagGroups", group.Name)
		}
	}
	for key := range fullOperations {
		if !covered[key] {
			t.Errorf("%s appears in no actor view", key)
		}
	}
}

func TestSwaggerUIOffersActorDefinitionsAndServesViews(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	Register(router)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/docs/", nil))
	page := recorder.Body.String()
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET /docs/ got %d", recorder.Code)
	}
	for _, want := range []string{
		`"urls.primaryName"`,
		`/docs/specs/superadmin.yaml`,
		`/docs/specs/cpo.yaml`,
		`/docs/specs/customers.yaml`,
		`/docs/specs/drivers.yaml`,
		`/docs/specs/system.yaml`,
		`All operations`,
		`docExpansion: "none"`,
		`showTopBar":true`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("Swagger UI page does not contain %q", want)
		}
	}

	for _, test := range []struct {
		method string
		path   string
		want   int
	}{
		{http.MethodGet, "/docs/specs/cpo.yaml", http.StatusOK},
		{http.MethodHead, "/docs/specs/drivers.yaml", http.StatusOK},
		{http.MethodPost, "/docs/specs/cpo.yaml", http.StatusMethodNotAllowed},
		{http.MethodGet, "/docs/specs/unknown.yaml", http.StatusNotFound},
	} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(test.method, test.path, nil))
		if recorder.Code != test.want {
			t.Errorf("%s %s got %d, want %d", test.method, test.path, recorder.Code, test.want)
		}
		if test.want == http.StatusOK && test.method == http.MethodGet &&
			!strings.HasPrefix(recorder.Body.String(), "openapi: 3.1.0") {
			t.Errorf("%s %s did not return an OpenAPI document", test.method, test.path)
		}
	}
}
