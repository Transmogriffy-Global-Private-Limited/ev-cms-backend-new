package activity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var (
	auditCall = regexp.MustCompile(`(?i)audit`)
	code      = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)+_?$`)
)

// platformOnly packages write audit rows without a CPO, so none of them can
// reach a CPO's log.
var platformOnly = []string{"activity", "subscriptions", "superadmin", "platformops"}

// notActions are codes near audit writes that are not actions of a CPO's log.
var notActions = []string{
	"CUSTOMER_AUTH_SESSION", "COW_DRIVER_AUTH_SESSION", "COW_DRIVER_ACCOUNT", "AUTH_SESSION", "COW_ADDRESS", "SUPPORT_TICKET", "CHARGING_SESSION",
	"CPO_STAFF_", "CPO_STATUS_", "PASSWORD_RESET", "PASSWORD_CHANGED",
	"AUTH_PASSWORD_RESET", // written without a CPO
}

// Every audit action written anywhere in the source must have a sentence, be
// the customer's or Driver's own, or be listed above. This finds the codes in
// calls of a function named *audit* and in models.AuditLog values, following
// constants and variables by name.
func TestEveryAuditActionHasASentence(t *testing.T) {
	files := map[string][]*ast.File{}
	set := token.NewFileSet()
	if err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(set, path, nil, 0)
		files[filepath.Dir(path)] = append(files[filepath.Dir(path)], file)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	literal := func(node ast.Expr) string {
		if basic, ok := node.(*ast.BasicLit); ok && basic.Kind == token.STRING {
			if value, err := strconv.Unquote(basic.Value); err == nil && code.MatchString(value) {
				return value
			}
		}
		return ""
	}
	// Every code a name is given, per package and once for all exported ones.
	values := map[string]map[string][]string{}
	for dir, list := range files {
		values[dir] = map[string][]string{}
		give := func(name, value string) {
			if value != "" {
				values[dir][name] = append(values[dir][name], value)
			}
		}
		for _, file := range list {
			ast.Inspect(file, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.ValueSpec:
					for index, name := range node.Names {
						if index < len(node.Values) {
							give(name.Name, literal(node.Values[index]))
						}
					}
				case *ast.AssignStmt:
					for index, left := range node.Lhs {
						if name, ok := left.(*ast.Ident); ok && index < len(node.Rhs) && len(node.Lhs) == len(node.Rhs) {
							give(name.Name, literal(node.Rhs[index]))
							if right, ok := node.Rhs[index].(*ast.Ident); ok {
								values[dir][name.Name] = append(values[dir][name.Name], values[dir][right.Name]...)
							}
						}
					}
				}
				return true
			})
		}
	}
	found := map[string]string{}
	for dir, list := range files {
		if slices.Contains(platformOnly, filepath.Base(dir)) {
			continue
		}
		collect := func(node ast.Expr) {
			ast.Inspect(node, func(inner ast.Node) bool {
				switch inner := inner.(type) {
				case *ast.CompositeLit:
					return false // the details, not the action
				case *ast.BasicLit:
					if value := literal(inner); value != "" {
						found[value] = dir
					}
				case *ast.SelectorExpr:
					if owner, ok := inner.X.(*ast.Ident); ok {
						for _, value := range values[filepath.Join("..", owner.Name)][inner.Sel.Name] {
							found[value] = dir
						}
					}
				case *ast.Ident:
					if strings.Contains(strings.ToLower(inner.Name), "action") || strings.Contains(strings.ToLower(inner.Name), "audit") {
						for _, value := range values[dir][inner.Name] {
							found[value] = dir
						}
					}
				}
				return true
			})
		}
		for _, file := range list {
			ast.Inspect(file, func(node ast.Node) bool {
				switch node := node.(type) {
				case *ast.CallExpr:
					name := ""
					switch function := node.Fun.(type) {
					case *ast.Ident:
						name = function.Name
					case *ast.SelectorExpr:
						name = function.Sel.Name
					}
					// Functions that hand the action on: a Unit change returns
					// its action, a scoped tariff delete takes it.
					if auditCall.MatchString(name) || name == "deleteScopedTariff" || name == "replacePasswordTx" {
						for _, argument := range node.Args {
							collect(argument)
						}
					}
				case *ast.CompositeLit:
					if kind, ok := node.Type.(*ast.SelectorExpr); ok && kind.Sel.Name == "AuditLog" {
						for _, element := range node.Elts {
							if pair, ok := element.(*ast.KeyValueExpr); ok && pair.Key.(*ast.Ident).Name == "Action" {
								collect(pair.Value)
							}
						}
					}
				case *ast.ReturnStmt:
					for _, value := range node.Results {
						if text := literal(value); strings.HasPrefix(text, "COW_UNIT_") {
							found[text] = dir
						}
					}
				}
				return true
			})
		}
	}
	if len(found) < 100 {
		t.Fatalf("found only %d audit actions: the search is broken", len(found))
	}
	for value, dir := range found {
		if _, ok := catalog[value]; !ok && !slices.Contains(hidden, value) && !slices.Contains(ownActions, value) && !slices.Contains(notActions, value) {
			t.Errorf("%s writes %s: give it a sentence in catalog.go", dir, value)
		}
	}
	// The other way round: a sentence for an action nobody writes is a typo.
	for value := range catalog {
		if _, ok := found[value]; !ok && !strings.HasPrefix(value, "CPO_STATUS_") && !strings.HasPrefix(value, "CPO_STAFF_") {
			t.Errorf("no code writes %s", value)
		}
	}
}

// Every sentence reads well with nothing recorded, and never breaks.
func TestSentencesWithoutDetails(t *testing.T) {
	for name, entry := range catalog {
		if !slices.Contains(Areas, entry.area) || (entry.subjectType == "") != (entry.subjectKey == "") {
			t.Errorf("%s has area %q and subject %q %q", name, entry.area, entry.subjectType, entry.subjectKey)
		}
		text := entry.text(facts{details: map[string]any{}, names: map[uuid.UUID]string{}})
		if text == "" || strings.Contains(text, "  ") || strings.Contains(text, "<nil>") || strings.HasSuffix(text, " ") {
			t.Errorf("%s reads %q", name, text)
		}
	}
}

func TestSentences(t *testing.T) {
	hub, group, zone, person := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	names := map[uuid.UUID]string{hub: "Salt Lake", group: "Taxi fleet", zone: "Central", person: "Asha Sen"}
	at := time.Date(2026, 12, 23, 5, 35, 0, 0, time.UTC)
	for _, tc := range []struct {
		action    string
		details   map[string]any
		customers bool
		want      string
	}{
		{"HUB_TARIFF_UPDATED", map[string]any{"hub_id": hub.String(), "changed_fields": map[string]any{"price_per_unit": "20"}, "previous_fields": map[string]any{"price_per_unit": "18.0000"}}, true,
			"changed the price of hub Salt Lake from ₹18.00 to ₹20.00"},
		{"HUB_TARIFF_UPDATED", map[string]any{"tariff_id": uuid.NewString(), "changed_fields": map[string]any{"price_per_unit": "20", "is_active": true}}, true,
			"changed the price of a hub to ₹20.00; also in use to yes"},
		{"USER_GROUP_TARIFF_UPDATED", map[string]any{"user_group_id": group.String(), "changed_fields": map[string]any{"end_date": "2026-12-31T18:30:00Z"}, "previous_fields": map[string]any{"end_date": nil}}, true,
			"changed the price rules of customer group Taxi fleet: end from not set to 1 Jan 2027, 00:00"},
		{"HUB_TARIFF_DELETED", map[string]any{"target_id": hub.String(), "price_per_unit": "0.125"}, true, "deleted the price ₹0.125 of hub Salt Lake"},
		{"HUB_DELETED", map[string]any{"hub_id": uuid.NewString(), "name": "Old Hub"}, true, "deleted hub Old Hub"},
		{"HUB_UPDATED", map[string]any{"hub_id": hub.String(), "changed_fields": map[string]any{"name": "Salt Lake", "address": "secret street"}}, true, "changed hub Salt Lake (address, name)"},
		{"CHARGER_UPDATED", map[string]any{"charger_id": "abc123", "changed_fields": map[string]any{"max_power_kw": 7.4}}, true, "changed charger abc123 (max power kW)"},
		{"CPO_SETTINGS_UPDATED", map[string]any{"changed_fields": map[string]any{"wallet_min_balance": float64(125000)}, "previous_fields": map[string]any{"wallet_min_balance": float64(50)}, "invoice_logo_changed": true}, true,
			"changed the settings: lowest wallet balance to start from ₹50.00 to ₹1,25,000.00, invoice logo"},
		{"CPO_ALERT_SETTINGS_UPDATED", map[string]any{"changed_fields": map[string]any{"charger_offline_enabled": false, "charger_switching_count": float64(5), "dispute_waiting_after_hours": float64(1)},
			"previous_fields": map[string]any{"charger_offline_enabled": true, "charger_switching_count": float64(3), "dispute_waiting_after_hours": float64(24)}}, true,
			"changed the office alerts: charger offline alert on from yes to no, charger reconnecting alert at from 3 times to 5 times, unanswered dispute alert after from 24 hours to 1 hour"},
		{"USER_GROUP_MEMBER_ADDED", map[string]any{"customer_id": person.String(), "user_group_id": group.String()}, true, "added Asha Sen to customer group Taxi fleet"},
		{"USER_GROUP_MEMBER_ADDED", map[string]any{"customer_id": person.String(), "user_group_id": group.String()}, false, "added a customer to customer group Taxi fleet"},
		{"COW_PRICE_SHEET_VERSION_PUBLISHED", map[string]any{"zone_id": zone.String(), "channel": "ROAMING", "price_per_unit": "20.0000", "visit_fee": "50.00", "transport_fee": "10.00", "effective_from": "2027-01-01T00:00:00Z",
			"previous_fields": map[string]any{"price_per_unit": "18.0000", "visit_fee": "40.00", "transport_fee": "10.00"}}, true,
			"changed the roaming van price of Zone Central from ₹18.00 (visit fee ₹40.00, transport fee ₹10.00) to ₹20.00 (visit fee ₹50.00, transport fee ₹10.00), starting 1 Jan 2027, 05:30"},
		{"CHARGER_COMMAND_SENT", map[string]any{"charger_id": uuid.NewString(), "charger_code": "abc123", "kind": "UNLOCK_CONNECTOR", "connector_number": float64(2)}, true, "sent an unlock to charger abc123, connector 2"},
	} {
		if got := catalog[tc.action].text(facts{at: at, details: tc.details, names: names, customers: tc.customers}); got != tc.want {
			t.Errorf("%s\n got %q\nwant %q", tc.action, got, tc.want)
		}
	}
}
