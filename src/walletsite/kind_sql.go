package walletsite

import "strings"

// The same rules as Tags, written as SQL, for lists that filter by site and
// for analytics that add money up by site. Aliases: {s} charging_sessions,
// {i} its charging_start_intents row, {c} its charger (both LEFT JOINed).
const (
	sessionHubSQL  = `COALESCE(CASE WHEN {i}.tax_snapshot->>'hub_id' ~ '` + uuidPattern + `' THEN ({i}.tax_snapshot->>'hub_id')::uuid END, {c}.hub_id)`
	sessionKindSQL = `CASE WHEN COALESCE({i}.roaming_booking_id, {s}.roaming_booking_id) IS NOT NULL THEN '` + KindCowRoaming + `'
        WHEN {i}.charging_site_kind = 'COW_ZONE' THEN '` + KindCowFixed + `'
        WHEN ` + sessionHubSQL + ` IS NOT NULL THEN '` + KindHub + `' END`
)

func aliased(sql, session, start, charger string) string {
	return strings.NewReplacer("{s}", session, "{i}", start, "{c}", charger).Replace(sql)
}

// SessionKindSQL is the site kind of a charging session, NULL when unknown.
func SessionKindSQL(session, start, charger string) string {
	return aliased(sessionKindSQL, session, start, charger)
}

// SessionHubSQL is the hub a charging session took place at. Read it only
// when the kind is HUB.
func SessionHubSQL(session, start, charger string) string {
	return aliased(sessionHubSQL, session, start, charger)
}

// ValidKind reports whether a filter value is a site kind.
func ValidKind(kind string) bool {
	return kind == KindHub || kind == KindCowFixed || kind == KindCowRoaming
}
