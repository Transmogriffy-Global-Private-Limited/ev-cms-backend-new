package apidocs

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/swaggest/swgui"
	"github.com/swaggest/swgui/v5emb"
	"gopkg.in/yaml.v3"
)

//go:embed openapi.yaml
var specification []byte

const (
	specificationPath = "/openapi.yaml"
	documentationPath = "/docs/"
	// groupSpecPrefix serves one read-only actor view per x-tagGroups entry.
	// It sits under /docs/ so it is registered and disabled with Swagger UI.
	groupSpecPrefix = documentationPath + "specs/"
	documentTitle   = "TransEV EV CMS Administrative API"
)

// Register exposes the canonical OpenAPI contract and a self-contained Swagger
// UI. The UI assets are embedded in the application binary and do not depend
// on a public CDN.
//
// The UI top bar offers one definition per actor group (x-tagGroups in the
// canonical contract) plus the complete contract. Each actor view is derived
// at startup from the same embedded file; there is no second copy to edit.
func Register(router *gin.Engine) {
	router.GET(specificationPath, func(ctx *gin.Context) {
		ctx.Header("Cache-Control", "no-cache")
		ctx.Data(http.StatusOK, "application/yaml; charset=utf-8", specification)
	})
	router.GET("/docs", func(ctx *gin.Context) {
		ctx.Redirect(http.StatusTemporaryRedirect, documentationPath)
	})

	groups, err := GroupSpecifications()
	if err != nil {
		// The embedded contract is covered by tests, so this is unreachable in
		// a verified build. Keep the docs usable with the single full contract.
		groups = nil
	}
	ui := gin.WrapH(v5emb.NewWithConfig(uiConfig(groups))(
		documentTitle,
		specificationPath,
		documentationPath,
	))
	views := make(map[string][]byte, len(groups))
	for _, group := range groups {
		views[groupSpecPrefix+group.Slug+".yaml"] = group.Document
	}
	router.Any(documentationPath+"*any", func(ctx *gin.Context) {
		if document, ok := views[ctx.Request.URL.Path]; ok {
			if ctx.Request.Method != http.MethodGet && ctx.Request.Method != http.MethodHead {
				ctx.Status(http.StatusMethodNotAllowed)
				return
			}
			ctx.Header("Cache-Control", "no-cache")
			ctx.Data(http.StatusOK, "application/yaml; charset=utf-8", document)
			return
		}
		ui(ctx)
	})
}

// Specification returns a copy for contract validation without permitting a
// caller to mutate the embedded source.
func Specification() []byte {
	result := make([]byte, len(specification))
	copy(result, specification)
	return result
}

// GroupSpecification is one actor view of the canonical contract.
type GroupSpecification struct {
	Name       string
	Slug       string
	Tags       []string
	Operations int
	Document   []byte
}

var httpMethods = map[string]bool{
	"get": true, "put": true, "post": true, "delete": true,
	"options": true, "head": true, "patch": true, "trace": true,
}

// GroupSpecifications derives one OpenAPI document per x-tagGroups entry. A
// view keeps info, servers, security, and every component, but only the tags
// of its group and the operations carrying at least one of those tags.
func GroupSpecifications() ([]GroupSpecification, error) {
	var groupsDocument struct {
		TagGroups []struct {
			Name string   `yaml:"name"`
			Tags []string `yaml:"tags"`
		} `yaml:"x-tagGroups"`
	}
	if err := yaml.Unmarshal(specification, &groupsDocument); err != nil {
		return nil, fmt.Errorf("parse x-tagGroups: %w", err)
	}
	if len(groupsDocument.TagGroups) == 0 {
		return nil, fmt.Errorf("x-tagGroups is missing or empty")
	}

	result := make([]GroupSpecification, 0, len(groupsDocument.TagGroups))
	seen := make(map[string]bool)
	for _, group := range groupsDocument.TagGroups {
		slug := slugify(group.Name)
		if slug == "" || seen[slug] {
			return nil, fmt.Errorf("x-tagGroups name %q is empty or duplicated", group.Name)
		}
		seen[slug] = true
		document, operations, err := filterByTags(group.Tags)
		if err != nil {
			return nil, fmt.Errorf("build %s view: %w", group.Name, err)
		}
		result = append(result, GroupSpecification{
			Name:       group.Name,
			Slug:       slug,
			Tags:       append([]string(nil), group.Tags...),
			Operations: operations,
			Document:   document,
		})
	}
	return result, nil
}

func filterByTags(tags []string) ([]byte, int, error) {
	keep := make(map[string]bool, len(tags))
	for _, tag := range tags {
		keep[tag] = true
	}

	var root yaml.Node
	if err := yaml.Unmarshal(specification, &root); err != nil {
		return nil, 0, err
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, 0, fmt.Errorf("contract root is not a mapping")
	}
	top := root.Content[0]

	operations := 0
	filtered := make([]*yaml.Node, 0, len(top.Content))
	for index := 0; index+1 < len(top.Content); index += 2 {
		key, value := top.Content[index], top.Content[index+1]
		switch key.Value {
		case "x-tagGroups":
			continue
		case "tags":
			value.Content = keepSequence(value.Content, func(item *yaml.Node) bool {
				return keep[mappingValue(item, "name")]
			})
		case "paths":
			paths := make([]*yaml.Node, 0, len(value.Content))
			for pathIndex := 0; pathIndex+1 < len(value.Content); pathIndex += 2 {
				pathKey, item := value.Content[pathIndex], value.Content[pathIndex+1]
				members := make([]*yaml.Node, 0, len(item.Content))
				kept := 0
				for memberIndex := 0; memberIndex+1 < len(item.Content); memberIndex += 2 {
					name, operation := item.Content[memberIndex], item.Content[memberIndex+1]
					if httpMethods[name.Value] {
						if !operationHasTag(operation, keep) {
							continue
						}
						kept++
					}
					members = append(members, name, operation)
				}
				if kept == 0 {
					continue
				}
				item.Content = members
				operations += kept
				paths = append(paths, pathKey, item)
			}
			value.Content = paths
		}
		filtered = append(filtered, key, value)
	}
	top.Content = filtered

	document, err := yaml.Marshal(&root)
	if err != nil {
		return nil, 0, err
	}
	return document, operations, nil
}

func operationHasTag(operation *yaml.Node, keep map[string]bool) bool {
	for index := 0; index+1 < len(operation.Content); index += 2 {
		if operation.Content[index].Value != "tags" {
			continue
		}
		for _, tag := range operation.Content[index+1].Content {
			if keep[tag.Value] {
				return true
			}
		}
	}
	return false
}

func mappingValue(node *yaml.Node, key string) string {
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1].Value
		}
	}
	return ""
}

func keepSequence(items []*yaml.Node, keep func(*yaml.Node) bool) []*yaml.Node {
	result := items[:0]
	for _, item := range items {
		if keep(item) {
			result = append(result, item)
		}
	}
	return result
}

func slugify(name string) string {
	var builder strings.Builder
	dash := false
	for _, character := range strings.ToLower(name) {
		switch {
		case character >= 'a' && character <= 'z', character >= '0' && character <= '9':
			builder.WriteRune(character)
			dash = false
		case builder.Len() > 0 && !dash:
			builder.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(builder.String(), "-")
}

type uiDefinition struct {
	URL  string `json:"url"`
	Name string `json:"name"`
}

// uiConfig shows the Swagger UI top bar with a definition selector: one entry
// per actor group, then the complete contract. Tags start collapsed and the
// tag filter box is enabled, so each view opens as a short list.
func uiConfig(groups []GroupSpecification) swgui.Config {
	settings := map[string]string{
		"docExpansion": `"none"`,
		"filter":       "true",
	}
	if len(groups) == 0 {
		return swgui.Config{SettingsUI: settings}
	}

	definitions := make([]uiDefinition, 0, len(groups)+1)
	for _, group := range groups {
		definitions = append(definitions, uiDefinition{
			URL:  groupSpecPrefix + group.Slug + ".yaml",
			Name: group.Name,
		})
	}
	definitions = append(definitions, uiDefinition{URL: specificationPath, Name: "All operations"})
	encoded, err := json.Marshal(definitions)
	if err != nil {
		return swgui.Config{SettingsUI: settings}
	}
	primary, _ := json.Marshal(definitions[0].Name)
	settings["urls"] = string(encoded)
	settings[`"urls.primaryName"`] = string(primary)
	return swgui.Config{ShowTopBar: true, SettingsUI: settings}
}
