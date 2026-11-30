package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/model"
)

// DefaultRecheckMinGap is the least time between two online advisory requests
// made by re-checks. It is the rate limit the application runs with.
const DefaultRecheckMinGap = time.Minute

// RecheckPolicyFor builds the policy for a configured interval. An empty or
// invalid interval leaves the scheduled re-check off.
func RecheckPolicyFor(every string) RecheckPolicy {
	p := RecheckPolicy{MinGap: DefaultRecheckMinGap}
	if d, err := time.ParseDuration(every); err == nil && d > 0 {
		p.Enabled = true
		p.Interval = d
	}
	return p
}

// maxChecks bounds the dated records kept for one audit.
const maxChecks = 100

// maxNotifications bounds the in-app notification list.
const maxNotifications = 500

// ErrRateLimited is returned when a re-check would query the online advisory
// source sooner than the configured gap allows.
var ErrRateLimited = errors.New("advisory source rate limit reached")

// RecheckPolicy configures the scheduled re-check and its rate limit.
type RecheckPolicy struct {
	// Enabled turns on the scheduled re-check. It is off by default, because a
	// scheduled check queries the advisory source for every stored audit.
	Enabled bool
	// Interval is how often the scheduler looks at the stored audits.
	Interval time.Duration
	// MinGap is the least time between two runs of the online advisory source
	// by re-checks, manual or scheduled. Zero means no limit. An offline check
	// reads a local database and is never limited.
	MinGap time.Duration
}

// AdvisoryCheck is the dated record of one advisory check of an audit.
type AdvisoryCheck struct {
	At time.Time `json:"at"`
	// Tree names the dependency tree that was checked: "current", or
	// "historical:<cutoff>" for the W13 tree. Records are compared only with
	// records of the same tree.
	Tree string `json:"tree"`
	// Mode is "online" or "offline": where the data came from.
	Mode string `json:"mode"`
	// DataVersion names the advisory data the check used. An offline check
	// names the database by its advisory count and last update. The live
	// service publishes no version, so an online check is named by its time.
	DataVersion string `json:"dataVersion"`
	// Checked is how many packages were looked up.
	Checked int `json:"checked"`
	// Failed lists the packages whose lookup failed. Their answers are unknown,
	// so the comparison never reads them as added or withdrawn.
	Failed []string `json:"failed,omitempty"`
	// Advisories are the advisories found, sorted by package and id.
	Advisories []model.Advisory `json:"advisories"`
}

// AdvisoryChange is an advisory present in two checks whose severity or fixed
// versions differ.
type AdvisoryChange struct {
	Before model.Advisory `json:"before"`
	After  model.Advisory `json:"after"`
}

// AdvisoryDiff is the difference between two dated checks of an audit.
type AdvisoryDiff struct {
	From        time.Time        `json:"from"`
	To          time.Time        `json:"to"`
	FromVersion string           `json:"fromDataVersion"`
	ToVersion   string           `json:"toDataVersion"`
	Added       []model.Advisory `json:"added"`
	Withdrawn   []model.Advisory `json:"withdrawn"`
	Changed     []AdvisoryChange `json:"changed"`
}

// Notification is an in-app notice that a re-check found a new advisory for a
// package of an audit.
type Notification struct {
	ID         int            `json:"id"`
	AuditID    string         `json:"auditId"`
	AuditName  string         `json:"auditName"`
	AdvisoryID string         `json:"advisoryId"`
	Package    model.PURL     `json:"package"`
	Severity   model.Severity `json:"severity"`
	Date       time.Time      `json:"date"`
	Read       bool           `json:"read"`
}

// RecheckResult is the outcome of a re-check: the new record and what changed
// since the record before it.
type RecheckResult struct {
	Check AdvisoryCheck `json:"check"`
	// First is true when the audit had no earlier record to compare with.
	First bool         `json:"first"`
	Diff  AdvisoryDiff `json:"diff"`
}

// advKey identifies an advisory for one package.
type advKey struct {
	pkg model.PURL
	id  string
}

func keyOf(adv model.Advisory) advKey { return advKey{pkg: adv.Package, id: adv.ID} }

// dataVersion names the advisory data a check used.
func dataVersion(st advisory.Status, at time.Time) string {
	if st.Mode == "offline" {
		return fmt.Sprintf("offline: %d advisories, database updated %s",
			st.Count, st.UpdatedAt.UTC().Format(time.RFC3339))
	}
	return "osv live, queried " + at.UTC().Format(time.RFC3339)
}

// Tree labels. treeCurrent is the tree the audit was built with; a historical
// tree is labelled with its cutoff.
const (
	treeCurrent    = "current"
	treeHistorical = "historical:"
)

// ErrNoHistoricalTree is returned when a re-check asks for the historical tree
// of an audit that has none resolved.
var ErrNoHistoricalTree = errors.New("no historical tree is resolved for this audit: resolve one with a cutoff first")

// activeTreeLocked names the tree the audit is on. The caller holds a.mu.
func (a *Audit) activeTreeLocked() string {
	if a.historicalOn {
		return treeHistorical + a.historicalCutoff.UTC().Format(time.RFC3339)
	}
	return treeCurrent
}

// selectTreeLocked returns the label and copies of the packages and edges of
// the tree asked for: "" is the tree the audit is on, "current" the tree the
// audit was built with, and "historical" the W13 tree. The caller holds a.mu.
func (a *Audit) selectTreeLocked(want string) (string, []model.Package, []model.GraphEdge, error) {
	copyOf := func(pkgs []model.Package, edges []model.GraphEdge) ([]model.Package, []model.GraphEdge) {
		return append([]model.Package(nil), pkgs...), append([]model.GraphEdge(nil), edges...)
	}
	switch want {
	case "", a.activeTreeLocked():
		pkgs, edges := copyOf(a.packages, a.edges)
		return a.activeTreeLocked(), pkgs, edges, nil
	case treeCurrent:
		// Only a historical tree can be on while the current one is kept
		// aside; otherwise the active tree is the current one.
		if !a.historicalOn {
			pkgs, edges := copyOf(a.packages, a.edges)
			return treeCurrent, pkgs, edges, nil
		}
		pkgs, edges := copyOf(a.currentPackages, a.currentEdges)
		return treeCurrent, pkgs, edges, nil
	case "historical":
		if !a.historicalOn {
			return "", nil, nil, ErrNoHistoricalTree
		}
		pkgs, edges := copyOf(a.packages, a.edges)
		return a.activeTreeLocked(), pkgs, edges, nil
	}
	return "", nil, nil, fmt.Errorf("unknown tree %q: use \"current\" or \"historical\"", want)
}

// treeLabelText is the wording of a finding's label for the tree it came from.
func treeLabelText(tree string) string {
	if tree == treeCurrent {
		return "applies to the current version of this package"
	}
	return "applies to the audited version"
}

// storeCheck records the result of an advisory check of one tree. It keeps the
// dated record and, per tree, marks advisories found for the first time and
// notifies the app of the ones a later check added. The audit's own packages
// and advisory list are updated only when the tree is the one the audit is on.
func (m *Manager) storeCheck(a *Audit, id, tree string, all []model.Advisory, byPkg map[string][]model.Advisory,
	sourceImports map[model.PURL]*model.SourceImport, checked int, failed []string, st advisory.Status, at time.Time) {

	failedPkg := make(map[model.PURL]bool, len(failed))
	for _, p := range failed {
		failedPkg[model.PURL(p)] = true
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	// The previous record of the same tree is the one this check is compared
	// with. A record of the other tree never is.
	var prev *AdvisoryCheck
	for i := len(a.checks) - 1; i >= 0; i-- {
		if a.checks[i].Tree == tree {
			p := a.checks[i]
			prev = &p
			break
		}
	}

	if a.firstSeen == nil {
		a.firstSeen = map[string]map[advKey]time.Time{}
		a.newSince = map[string]map[advKey]time.Time{}
	}
	if a.firstSeen[tree] == nil {
		a.firstSeen[tree] = map[advKey]time.Time{}
		a.newSince[tree] = map[advKey]time.Time{}
	}
	firstSeen, newSince := a.firstSeen[tree], a.newSince[tree]

	// An advisory that a successful check no longer returns is forgotten, so
	// it is "new" again if it comes back. An advisory of a package whose lookup
	// failed is kept as it was.
	current := make(map[advKey]bool, len(all))
	for _, adv := range all {
		current[keyOf(adv)] = true
	}
	for k := range firstSeen {
		if !current[k] && !failedPkg[k.pkg] {
			delete(firstSeen, k)
			delete(newSince, k)
		}
	}
	for _, adv := range all {
		k := keyOf(adv)
		if _, ok := firstSeen[k]; !ok {
			firstSeen[k] = at
			if prev != nil {
				newSince[k] = at
			}
		}
	}
	label := treeLabelText(tree)
	for i := range all {
		all[i].NewSince = newSince[keyOf(all[i])]
		all[i].Label = label
	}
	for _, advs := range byPkg {
		for j := range advs {
			advs[j].NewSince = newSince[keyOf(advs[j])]
			advs[j].Label = label
		}
	}

	check := AdvisoryCheck{
		At:          at,
		Tree:        tree,
		Mode:        st.Mode,
		DataVersion: dataVersion(st, at),
		Checked:     checked,
		Failed:      failed,
		Advisories:  append([]model.Advisory(nil), all...),
	}
	a.checks = append(a.checks, check)
	if len(a.checks) > maxChecks {
		a.checks = append([]AdvisoryCheck(nil), a.checks[len(a.checks)-maxChecks:]...)
	}

	if tree == a.activeTreeLocked() {
		// The packages carry the advisories of the latest check, so a withdrawn
		// advisory stops counting in the graph. A package whose lookup failed is
		// left as it was.
		for i := range a.packages {
			advs, ok := byPkg[string(a.packages[i].PURL)]
			if !ok {
				continue
			}
			a.packages[i].Vulnerabilities = advs
			var max model.Severity
			for _, adv := range advs {
				max = model.MaxSeverity(max, adv.Severity)
			}
			a.packages[i].MaxSeverity = max
		}
		a.advisories = all
		a.advisoriesByPkg = byPkg
		a.sourceImports = sourceImports
		a.advisoriesFetched = true
		a.advisoriesChecked = checked
	}

	if prev != nil {
		var notes []Notification
		for _, adv := range DiffChecks(*prev, check).Added {
			notes = append(notes, Notification{
				AuditID:    id,
				AuditName:  a.Package,
				AdvisoryID: adv.ID,
				Package:    adv.Package,
				Severity:   adv.Severity,
				Date:       at,
			})
		}
		m.notify(notes)
	}
}

// DiffChecks compares two dated checks. An advisory is added when it is in the
// later check only, withdrawn when it is in the earlier check only, and changed
// when its severity or fixed versions differ. A package whose lookup failed in
// either check is left out of the added and withdrawn lists.
func DiffChecks(from, to AdvisoryCheck) AdvisoryDiff {
	d := AdvisoryDiff{
		From:        from.At,
		To:          to.At,
		FromVersion: from.DataVersion,
		ToVersion:   to.DataVersion,
		Added:       []model.Advisory{},
		Withdrawn:   []model.Advisory{},
		Changed:     []AdvisoryChange{},
	}
	fromByKey := make(map[advKey]model.Advisory, len(from.Advisories))
	for _, adv := range from.Advisories {
		fromByKey[keyOf(adv)] = adv
	}
	toByKey := make(map[advKey]model.Advisory, len(to.Advisories))
	for _, adv := range to.Advisories {
		toByKey[keyOf(adv)] = adv
	}
	failedFrom := packageSet(from.Failed)
	failedTo := packageSet(to.Failed)

	for k, after := range toByKey {
		before, ok := fromByKey[k]
		if !ok {
			if !failedFrom[k.pkg] {
				d.Added = append(d.Added, after)
			}
			continue
		}
		if before.Severity != after.Severity || !equalStrings(before.FixedIn, after.FixedIn) {
			d.Changed = append(d.Changed, AdvisoryChange{Before: before, After: after})
		}
	}
	for k, before := range fromByKey {
		if _, ok := toByKey[k]; !ok && !failedTo[k.pkg] {
			d.Withdrawn = append(d.Withdrawn, before)
		}
	}
	sortAdvisories(d.Added)
	sortAdvisories(d.Withdrawn)
	sort.Slice(d.Changed, func(i, j int) bool {
		return sortKey(d.Changed[i].After) < sortKey(d.Changed[j].After)
	})
	return d
}

func packageSet(purls []string) map[model.PURL]bool {
	out := make(map[model.PURL]bool, len(purls))
	for _, p := range purls {
		out[model.PURL(p)] = true
	}
	return out
}

func sortKey(adv model.Advisory) string { return string(adv.Package) + "|" + adv.ID }

func sortAdvisories(list []model.Advisory) {
	sort.Slice(list, func(i, j int) bool { return sortKey(list[i]) < sortKey(list[j]) })
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Checks returns the dated records of an audit, oldest first.
func (m *Manager) Checks(id string) ([]AdvisoryCheck, error) {
	a, err := m.audit(id)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]AdvisoryCheck, len(a.checks))
	copy(out, a.checks)
	return out, nil
}

// ExportDiff returns, as JSON, what changed between two dated checks of an
// audit: the advisories added, withdrawn and changed. The indexes refer to
// the list Checks returns, oldest first. Two checks of different trees are not
// comparable, so they are refused.
func (m *Manager) ExportDiff(id string, from, to int) ([]byte, error) {
	checks, err := m.Checks(id)
	if err != nil {
		return nil, err
	}
	if from < 0 || from >= len(checks) || to < 0 || to >= len(checks) {
		return nil, fmt.Errorf("audit %s has %d checks: indexes %d and %d are not both in range", id, len(checks), from, to)
	}
	if checks[from].Tree != checks[to].Tree {
		return nil, fmt.Errorf("checks %d and %d are of different trees (%s, %s): compare checks of one tree", from, to, checks[from].Tree, checks[to].Tree)
	}
	return json.MarshalIndent(DiffChecks(checks[from], checks[to]), "", "  ")
}

// Recheck runs advisory matching again on the dependency list of the tree the
// audit is on. It is RecheckTree with the active tree.
func (m *Manager) Recheck(ctx context.Context, id string) (*RecheckResult, error) {
	return m.RecheckTree(ctx, id, "")
}

// RecheckTree runs advisory matching again on the stored dependency list of
// one tree: "" for the tree the audit is on, "current" for the tree it was
// built with, or "historical" for the W13 tree at its cutoff. Nothing is
// downloaded: the versions were recorded when the audit was made. The result
// compares the check with the previous check of the same tree.
//
// The check uses the advisory source in its current mode. Offline, it reads
// the local database and sends no request. Online, it is subject to the rate
// limit of the recheck policy.
func (m *Manager) RecheckTree(ctx context.Context, id, tree string) (*RecheckResult, error) {
	a, err := m.audit(id)
	if err != nil {
		return nil, err
	}
	if m.deps.Advisory == nil {
		return nil, ErrNoAdvisorySource
	}
	a.mu.RLock()
	label, _, _, selErr := a.selectTreeLocked(tree)
	a.mu.RUnlock()
	if selErr != nil {
		return nil, selErr
	}
	st := m.AdvisoryStatus()
	if !st.Available {
		return nil, fmt.Errorf("advisory source unavailable (%s): nothing was checked", st.Error)
	}
	if st.Mode == "online" {
		if err := m.reserveOnlineRequest(); err != nil {
			return nil, err
		}
	}
	if _, err := m.fetchAdvisories(ctx, id, true, tree); err != nil {
		return nil, err
	}

	checks, err := m.Checks(id)
	if err != nil {
		return nil, err
	}
	var same []AdvisoryCheck
	for _, c := range checks {
		if c.Tree == label {
			same = append(same, c)
		}
	}
	if len(same) == 0 {
		return nil, errors.New("the re-check completed without an advisory record")
	}
	res := &RecheckResult{Check: same[len(same)-1]}
	if len(same) < 2 {
		res.First = true
		res.Diff = DiffChecks(res.Check, res.Check)
	} else {
		res.Diff = DiffChecks(same[len(same)-2], res.Check)
	}
	return res, nil
}

// reserveOnlineRequest enforces the rate limit on the online advisory source.
func (m *Manager) reserveOnlineRequest() error {
	gap := m.deps.Recheck.MinGap
	if gap <= 0 {
		return nil
	}
	m.rateMu.Lock()
	defer m.rateMu.Unlock()
	now := m.now()
	if !m.lastOnline.IsZero() && now.Sub(m.lastOnline) < gap {
		return fmt.Errorf("%w: the next online check can run at %s",
			ErrRateLimited, m.lastOnline.Add(gap).UTC().Format(time.RFC3339))
	}
	m.lastOnline = now
	return nil
}

// RunScheduledRechecks makes one pass of the scheduled re-check over the stored
// audits, oldest first. It does nothing unless the policy is enabled. When the
// rate limit is reached it stops, and the rest wait for the next pass.
//
// It returns how many audits were checked and how many were deferred.
func (m *Manager) RunScheduledRechecks(ctx context.Context) (checked, deferred int) {
	if !m.deps.Recheck.Enabled || m.deps.Advisory == nil {
		return 0, 0
	}
	ids := m.auditIDs()
	for i, id := range ids {
		if ctx.Err() != nil {
			return checked, 0
		}
		result, err := m.Recheck(ctx, id)
		if errors.Is(err, ErrRateLimited) {
			return checked, len(ids) - i
		}
		if err == nil {
			checked++
			m.emit(model.Event{Type: model.EventAdvisories, AuditID: id, Data: map[string]any{
				"newCount": len(result.Diff.Added),
				"mode":     result.Check.Mode,
			}})
		}
	}
	return checked, 0
}

// StartScheduledRechecks runs RunScheduledRechecks every Interval until ctx is
// done. It starts nothing unless the policy is enabled.
func (m *Manager) StartScheduledRechecks(ctx context.Context) {
	p := m.deps.Recheck
	if !p.Enabled || p.Interval <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(p.Interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				m.RunScheduledRechecks(ctx)
			}
		}
	}()
}

// autoCheckLocal runs the advisory check of a local project in the background,
// once the project is ready.
func (m *Manager) autoCheckLocal(id string) {
	go func() {
		if _, err := m.FetchAdvisories(context.Background(), id, false); err != nil {
			m.emit(model.Event{Type: model.EventAuditProgress, AuditID: id, Phase: "advisories", Error: err.Error()})
			return
		}
		advisories, _ := m.Advisories(id)
		m.emit(model.Event{Type: model.EventAdvisories, AuditID: id,
			Data: map[string]any{"count": len(advisories), "mode": m.AdvisoryMode()}})
	}()
}

// Notifications returns the in-app notices, newest first.
func (m *Manager) Notifications() []Notification {
	m.notesMu.Lock()
	defer m.notesMu.Unlock()
	out := make([]Notification, len(m.notes))
	for i, n := range m.notes {
		out[len(m.notes)-1-i] = n
	}
	return out
}

// MarkNotificationsRead marks every notice as read.
func (m *Manager) MarkNotificationsRead() {
	m.notesMu.Lock()
	defer m.notesMu.Unlock()
	for i := range m.notes {
		m.notes[i].Read = true
	}
}

func (m *Manager) notify(ns []Notification) {
	if len(ns) == 0 {
		return
	}
	m.notesMu.Lock()
	defer m.notesMu.Unlock()
	for _, n := range ns {
		m.nextNoteID++
		n.ID = m.nextNoteID
		m.notes = append(m.notes, n)
	}
	if len(m.notes) > maxNotifications {
		m.notes = append([]Notification(nil), m.notes[len(m.notes)-maxNotifications:]...)
	}
}

// auditIDs returns the ids of the audits that hold a dependency list, the
// least recently checked first, so that a rate limit that stops a pass early
// does not always leave the same audits unchecked.
func (m *Manager) auditIDs() []string {
	type entry struct {
		id      string
		checked time.Time
	}
	m.mu.RLock()
	entries := make([]entry, 0, len(m.audits))
	for id, a := range m.audits {
		a.mu.RLock()
		if len(a.packages) > 0 && !a.sourcesDeleted {
			e := entry{id: id}
			if n := len(a.checks); n > 0 {
				e.checked = a.checks[n-1].At
			}
			entries = append(entries, e)
		}
		a.mu.RUnlock()
	}
	m.mu.RUnlock()
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].checked.Equal(entries[j].checked) {
			return entries[i].checked.Before(entries[j].checked)
		}
		return entries[i].id < entries[j].id
	})
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.id
	}
	return ids
}

// lastCheckOf returns the latest record of a tree, or nil.
func lastCheckOf(checks []AdvisoryCheck, tree string) *AdvisoryCheck {
	for i := len(checks) - 1; i >= 0; i-- {
		if checks[i].Tree == tree {
			return &checks[i]
		}
	}
	return nil
}

func lastCheckMode(checks []AdvisoryCheck, tree string) string {
	if c := lastCheckOf(checks, tree); c != nil {
		return c.Mode
	}
	return ""
}

func lastCheckVersion(checks []AdvisoryCheck, tree string) string {
	if c := lastCheckOf(checks, tree); c != nil {
		return c.DataVersion
	}
	return ""
}

func lastCheckTime(checks []AdvisoryCheck, tree string) *time.Time {
	if c := lastCheckOf(checks, tree); c != nil {
		t := c.At
		return &t
	}
	return nil
}
