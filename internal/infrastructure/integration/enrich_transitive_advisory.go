package integration

import (
	"context"
	"log/slog"
	"sort"
	"sync"
	"time"

	domain "github.com/future-architect/uzomuzo-oss/internal/domain/analysis"
	"github.com/future-architect/uzomuzo-oss/internal/domain/config"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/depsdev"
)

// enrichTransitiveAdvisories fetches advisory keys for transitive dependencies and appends
// them to lifecycle-relevant versions (Stable, MaxSemver) on each Analysis.
//
// It reuses the dependency graph data already fetched by enrichDependencyCounts to avoid
// redundant API calls. For each dependency graph, it calls FetchTransitiveAdvisoryKeys to
// get advisory keys for all non-SELF nodes, then enriches the advisories with severity data.
//
// Advisory deduplication: if a transitive advisory ID already exists as a direct advisory
// on the same VersionDetail, the transitive entry is skipped (DIRECT takes precedence).
//
// A missing deps.dev detail removes an advisory only when OSV confirms its
// withdrawal. Returns active v4 candidates for the notice check. See ADR-0036.
// DDD Layer: Infrastructure (best-effort enrichment)
func (s *IntegrationService) enrichTransitiveAdvisories(
	ctx context.Context,
	purls []string,
	analyses map[string]*domain.Analysis,
	depsGraphResults map[string]*depsdev.DependenciesResponse,
	confirmedDirect map[string]struct{},
) map[string]domain.AdvisoryRecord {
	if len(depsGraphResults) == 0 {
		return nil
	}

	// Mark existing direct advisories with explicit Relation before adding transitive ones.
	for _, a := range analyses {
		if a == nil || a.ReleaseInfo == nil {
			continue
		}
		markDirectAdvisories(a.ReleaseInfo.StableVersion)
		markDirectAdvisories(a.ReleaseInfo.MaxSemverVersion)
	}

	// Collect transitive advisory keys for all dependency graphs.
	// Multiple original PURLs may resolve to the same effective dependency graph.
	// Cache transitive advisory keys per graph to avoid repeating external API calls.
	perAnalysis := make(map[string][]domain.Advisory, len(depsGraphResults))
	allAdvisoryIDs := make(map[string]struct{})
	transitiveKeysByDeps := make(map[*depsdev.DependenciesResponse]map[string][]depsdev.AdvisoryKey, len(depsGraphResults))

	for _, p := range purls {
		deps, ok := depsGraphResults[p]
		if !ok || deps == nil {
			continue
		}

		transitiveKeys, cached := transitiveKeysByDeps[deps]
		if !cached {
			var err error
			transitiveKeys, err = s.depsdevClient.FetchTransitiveAdvisoryKeys(ctx, deps)
			if err != nil {
				slog.Debug("transitive_advisory_fetch_failed", "purl", p, "error", err)
				continue
			}
			transitiveKeysByDeps[deps] = transitiveKeys
		}

		a := analyses[p]
		if a == nil || a.ReleaseInfo == nil {
			continue
		}

		// Collect all transitive entries without pre-filtering by direct advisory IDs.
		// Deduplication against direct advisories is performed per-VersionDetail in
		// appendTransitiveAdvisories, ensuring each version is evaluated independently.
		// Sort dependency names for deterministic output order.
		depNames := make([]string, 0, len(transitiveKeys))
		for depName := range transitiveKeys {
			depNames = append(depNames, depName)
		}
		sort.Strings(depNames)

		var entries []domain.Advisory
		for _, depName := range depNames {
			advisoryKeys := append([]depsdev.AdvisoryKey(nil), transitiveKeys[depName]...)
			sort.Slice(advisoryKeys, func(i, j int) bool {
				return advisoryKeys[i].ID < advisoryKeys[j].ID
			})
			for _, ak := range advisoryKeys {
				if _, removed := confirmedDirect[ak.ID]; removed {
					continue
				}
				srcName, url := classifyAdvisory(ak.ID)
				entries = append(entries, domain.Advisory{
					ID:             ak.ID,
					Source:         srcName,
					URL:            url,
					Relation:       domain.AdvisoryRelationTransitive,
					DependencyName: depName,
				})
				allAdvisoryIDs[ak.ID] = struct{}{}
			}
		}
		if len(entries) > 0 {
			perAnalysis[p] = entries
		}
	}

	if len(allAdvisoryIDs) == 0 {
		return nil
	}

	// Fetch severity details for all transitive advisory IDs.
	ids := make([]string, 0, len(allAdvisoryIDs))
	for id := range allAdvisoryIDs {
		ids = append(ids, id)
	}
	slog.Debug("fetching_transitive_advisory_severity", "unique_ids", len(ids))
	details, missing := s.depsdevClient.FetchAdvisoriesBatchWithStatus(ctx, ids)
	threshold := assessorHighSeverityThreshold()
	osvFacts := s.fetchDependencyAdvisoryOSVFacts(ctx, details, missing)
	confirmedDependency := make(map[string]struct{})
	for id := range missing {
		if osvFacts[id].lookup == domain.AdvisoryRecordWithdrawn {
			confirmedDependency[id] = struct{}{}
		}
	}
	if len(confirmedDependency) > 0 {
		for _, a := range analyses {
			if a != nil {
				filterSelectedWithdrawnAdvisories(a.ReleaseInfo, confirmedDependency)
			}
		}
	}

	// Append enriched transitive advisories to lifecycle-relevant versions.
	// Only attach to versions whose dependency graph was actually fetched.
	// The graph is fetched for the PURL's version (requested or effective),
	// which may differ from StableVersion when users specify an older version.
	for p, entries := range perAnalysis {
		a := analyses[p]
		if a == nil || a.ReleaseInfo == nil {
			continue
		}
		kept := entries[:0]
		for i := range entries {
			if _, removed := confirmedDependency[entries[i].ID]; removed {
				slog.Debug("withdrawn_advisory_removed", "id", entries[i].ID, "relation", domain.AdvisoryRelationTransitive)
				continue
			}
			if detail := details[entries[i].ID]; detail != nil {
				entries[i].Title = detail.Title
				entries[i].CVSS3Score = detail.CVSS3Score
				if detail.CVSS3Score == 0 {
					f := osvFacts[entries[i].ID]
					entries[i].CVSS4Score, entries[i].CVSS4Known = f.rec.CVSS4Score, f.rec.CVSS4Known
					entries[i].CVSS4LookupFailed = f.lookup == domain.AdvisoryRecordLookupFailed
				}
				score, known := entries[i].EffectiveSeverityScore()
				entries[i].Severity = domain.SeverityFromScore(score, known)
				if f, ok := osvFacts[entries[i].ID]; ok && entries[i].IsKnownHighSeverity(threshold) {
					entries[i].RecordLookup = f.lookup
					entries[i].Published = f.rec.Published
					entries[i].ReviewedSeverity = f.rec.Severity
				}
			}
			kept = append(kept, entries[i])
		}
		graphVersion := depsGraphResults[p].SelfVersion()
		for _, vd := range []*domain.VersionDetail{
			a.ReleaseInfo.StableVersion,
			a.ReleaseInfo.MaxSemverVersion,
		} {
			if vd != nil && (graphVersion == "" || vd.Version == graphVersion) {
				appendTransitiveAdvisories(vd, kept)
			}
		}
	}
	return noticeRecords(details, osvFacts)
}

// osvFactWorkers bounds concurrent /v1/vulns/{id} lookups.
const osvFactWorkers = 8

// osvFactsBudget bounds all /v1/vulns/{id} lookups of one enrichment. Each
// lookup retries on its own, so with OSV down a scan would otherwise grow by
// minutes; IDs not answered in time are recorded as failed lookups.
const osvFactsBudget = 30 * time.Second

// osvFact is what the OSV lookup of one advisory ID found.
type osvFact struct {
	rec    domain.AdvisoryRecord
	lookup domain.AdvisoryRecordLookup
}

// fetchDependencyAdvisoryOSVFacts selects known-HIGH IDs for age facts, zero-v3
// IDs for v4 fallback, and deps.dev 404 IDs for withdrawal checks. It makes
// one bounded OSV request per unique ID. See ADR-0032, ADR-0036, ADR-0037.
func (s *IntegrationService) fetchDependencyAdvisoryOSVFacts(ctx context.Context, details map[string]*depsdev.AdvisoryDetail, missingIDs ...map[string]struct{}) map[string]osvFact {
	threshold := assessorHighSeverityThreshold()
	highIDs := make(map[string]struct{})
	v4IDs := make(map[string]struct{})
	for id, d := range details {
		if d == nil {
			continue
		}
		if d.CVSS3Score >= threshold {
			highIDs[id] = struct{}{}
		} else if d.CVSS3Score == 0 {
			v4IDs[id] = struct{}{}
		}
	}
	missing := make(map[string]struct{})
	for _, group := range missingIDs {
		for id := range group {
			missing[id] = struct{}{}
		}
	}
	return s.fetchAdvisoryOSVFacts(ctx, orderedOSVFactIDs(missing, highIDs, v4IDs))
}

// orderedOSVFactIDs keeps existing withdrawal and age checks ahead of v4 fallback work.
func orderedOSVFactIDs(missing, high, v4 map[string]struct{}) []string {
	seen := make(map[string]struct{})
	var ids []string
	for _, group := range []map[string]struct{}{missing, high, v4} {
		for _, id := range sortedIDs(group) {
			if _, ok := seen[id]; !ok {
				ids = append(ids, id)
				seen[id] = struct{}{}
			}
		}
	}
	return ids
}

func sortedIDs(ids map[string]struct{}) []string {
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// fetchAdvisoryOSVFacts dispatches IDs in caller order within its bounded budget;
// IDs still queued when the budget expires fail from the tail of that order.
// Callers must require a deps.dev 404 before treating withdrawal as removal.
// See ADR-0036.
func (s *IntegrationService) fetchAdvisoryOSVFacts(ctx context.Context, ids []string) map[string]osvFact {
	if s.osvClient == nil || len(ids) == 0 {
		return nil
	}
	unique := make(map[string]struct{}, len(ids))
	ordered := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, ok := unique[id]; !ok {
			unique[id] = struct{}{}
			ordered = append(ordered, id)
		}
	}
	ids = ordered
	budget := osvFactsBudget
	if s.osvFactsBudget > 0 {
		budget = s.osvFactsBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	out := make(map[string]osvFact, len(ids))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, osvFactWorkers)
	failRest := func(rest []string) {
		mu.Lock()
		defer mu.Unlock()
		for _, id := range rest {
			out[id] = osvFact{lookup: domain.AdvisoryRecordLookupFailed}
		}
	}
dispatch:
	for i, id := range ids {
		// Checked first: when a slot is also free, select picks at random.
		if ctx.Err() != nil {
			failRest(ids[i:])
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			failRest(ids[i:])
			break dispatch
		}
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			defer func() { <-sem }()
			rec, found, err := s.osvClient.GetVuln(ctx, id)
			f := osvFact{rec: rec, lookup: domain.AdvisoryRecordFound}
			switch {
			case err != nil:
				slog.Debug("osv_vuln_lookup_failed", "id", id, "error", err)
				f = osvFact{lookup: domain.AdvisoryRecordLookupFailed}
			case !found:
				f.lookup = domain.AdvisoryRecordNotFound
			case rec.Withdrawn:
				f.lookup = domain.AdvisoryRecordWithdrawn
			}
			mu.Lock()
			out[id] = f
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	failed := 0
	for _, f := range out {
		if f.lookup == domain.AdvisoryRecordLookupFailed {
			failed++
		}
	}
	slog.Debug("osv_advisory_facts", "ids", len(ids), "failed", failed)
	return out
}

// assessorHighSeverityThreshold is the HIGH threshold the lifecycle assessor
// applies. The assessor reads the default lifecycle config, not the loaded
// one, so this does too: a lookup threshold that differed would leave an
// advisory the assessor counts without a publication date.
func assessorHighSeverityThreshold() float64 {
	c := config.GetDefaultLifecycle()
	config.NormalizeLifecycleConfig(&c)
	return c.HighSeverityCVSSThreshold
}

// markDirectAdvisories sets Relation to DIRECT on all existing advisories in a VersionDetail.
func markDirectAdvisories(vd *domain.VersionDetail) {
	if vd == nil {
		return
	}
	for i := range vd.Advisories {
		if vd.Advisories[i].Relation == "" {
			vd.Advisories[i].Relation = domain.AdvisoryRelationDirect
		}
	}
}

// appendTransitiveAdvisories appends transitive advisories to a VersionDetail, deduplicating
// by advisory ID against existing entries. Sorts by effective severity score.
func appendTransitiveAdvisories(vd *domain.VersionDetail, advisories []domain.Advisory) {
	if vd == nil || len(advisories) == 0 {
		return
	}
	existing := make(map[string]struct{}, len(vd.Advisories))
	for _, a := range vd.Advisories {
		existing[a.ID] = struct{}{}
	}
	for _, a := range advisories {
		if _, ok := existing[a.ID]; ok {
			continue
		}
		vd.Advisories = append(vd.Advisories, a)
		existing[a.ID] = struct{}{}
	}
	sort.SliceStable(vd.Advisories, func(i, j int) bool {
		left, _ := vd.Advisories[i].EffectiveSeverityScore()
		right, _ := vd.Advisories[j].EffectiveSeverityScore()
		if left != right {
			return left > right
		}
		return vd.Advisories[i].ID < vd.Advisories[j].ID
	})
}
