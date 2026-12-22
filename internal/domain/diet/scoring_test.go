package diet

import (
	"math"
	"testing"
)

func TestComputeImpactScore_UnusedDep(t *testing.T) {
	graph := GraphMetrics{ExclusiveTransitiveCount: 100}
	coupling := CouplingAnalysis{IsUnused: true}
	health := HealthSignals{HealthRisk: 0.5}

	// maxExclusive=100: this dep IS the most impactful (exclusive=100)
	score := ComputeImpactScore(graph, coupling, health, 100)

	if score.CouplingEffort != 0.0 {
		t.Errorf("unused dep should have zero coupling effort, got %f", score.CouplingEffort)
	}
	if score.Difficulty != "trivial" {
		t.Errorf("unused dep should be trivial, got %s", score.Difficulty)
	}
	if score.PriorityScore <= 0 {
		t.Errorf("unused dep should have positive priority, got %f", score.PriorityScore)
	}
	// With graphImpact=1.0, healthRisk=0.5:
	// unusedBase = unusedGraphWeight*1.0 + unusedHealthWeight*0.5 + unusedBaseOffset = 0.65
	// multiplicative = 1.0 * 0.5 * 1.0 = 0.5
	// priority = max(0.5, 0.65) = 0.65
	const wantPriority = 0.65
	const tolerance = 0.001
	if score.PriorityScore < wantPriority-tolerance || score.PriorityScore > wantPriority+tolerance {
		t.Errorf("unused dep with max exclusive: PriorityScore = %f, want %f (±%f)", score.PriorityScore, wantPriority, tolerance)
	}
}

func TestComputeImpactScore_HeavilyCoupled(t *testing.T) {
	graph := GraphMetrics{ExclusiveTransitiveCount: 5}
	coupling := CouplingAnalysis{ImportFileCount: 50, CallSiteCount: 200, APIBreadth: 30}
	health := HealthSignals{HealthRisk: 0.8}

	// maxExclusive=100: this dep has modest exclusive count relative to max
	score := ComputeImpactScore(graph, coupling, health, 100)

	if score.Difficulty != "hard" {
		t.Errorf("heavily coupled dep should be hard, got %s", score.Difficulty)
	}
	if score.CouplingEffort < 0.6 {
		t.Errorf("heavily coupled dep should have high coupling effort, got %f", score.CouplingEffort)
	}
}

func TestRankEntries(t *testing.T) {
	entries := []DietEntry{
		{PURL: "low", Scores: ImpactScore{PriorityScore: 0.1}},
		{PURL: "high", Scores: ImpactScore{PriorityScore: 0.9}},
		{PURL: "mid", Scores: ImpactScore{PriorityScore: 0.5}},
	}
	RankEntries(entries)

	if entries[0].PURL != "high" || entries[0].Scores.Rank != 1 {
		t.Errorf("expected high first with rank 1, got %s rank %d", entries[0].PURL, entries[0].Scores.Rank)
	}
	if entries[1].PURL != "mid" || entries[1].Scores.Rank != 2 {
		t.Errorf("expected mid second with rank 2, got %s rank %d", entries[1].PURL, entries[1].Scores.Rank)
	}
	if entries[2].PURL != "low" || entries[2].Scores.Rank != 3 {
		t.Errorf("expected low third with rank 3, got %s rank %d", entries[2].PURL, entries[2].Scores.Rank)
	}
}

func TestClassifyDifficulty(t *testing.T) {
	tests := []struct {
		effort float64
		want   string
	}{
		{0.0, "trivial"},
		{0.1, "easy"},
		{0.24, "easy"},
		{0.25, "moderate"},
		{0.5, "moderate"},
		{0.6, "hard"},
		{0.9, "hard"},
	}
	for _, tt := range tests {
		got := classifyDifficulty(tt.effort)
		if got != tt.want {
			t.Errorf("classifyDifficulty(%f) = %s, want %s", tt.effort, got, tt.want)
		}
	}
}

func TestGraphResult_MaxExclusiveTransitiveCount(t *testing.T) {
	tests := []struct {
		name    string
		metrics map[string]*GraphMetrics
		want    int
	}{
		{"nil metrics", nil, 0},
		{"empty metrics", map[string]*GraphMetrics{}, 0},
		{"single entry", map[string]*GraphMetrics{"a": {ExclusiveTransitiveCount: 5}}, 5},
		{"multiple entries", map[string]*GraphMetrics{
			"a": {ExclusiveTransitiveCount: 5},
			"b": {ExclusiveTransitiveCount: 50},
			"c": {ExclusiveTransitiveCount: 10},
		}, 50},
		{"all zero", map[string]*GraphMetrics{
			"a": {ExclusiveTransitiveCount: 0},
			"b": {ExclusiveTransitiveCount: 0},
		}, 0},
		{"nil value in map", map[string]*GraphMetrics{
			"a": nil,
			"b": {ExclusiveTransitiveCount: 7},
		}, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gr := &GraphResult{Metrics: tt.metrics}
			got := gr.MaxExclusiveTransitiveCount()
			if got != tt.want {
				t.Errorf("MaxExclusiveTransitiveCount() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestNormalizeGraphImpact(t *testing.T) {
	tests := []struct {
		name         string
		exclusive    int
		maxExclusive int
		want         float64
	}{
		{"zero exclusive, max=50", 0, 50, 0.1},
		{"max exclusive, max=50", 50, 50, 1.0},
		{"half exclusive, max=50", 25, 50, 0.55},
		{"small exclusive, max=50", 1, 50, 0.118},
		{"zero maxExclusive", 5, 0, 0.1},
		{"exclusive exceeds max (defensive clamp)", 100, 47, 1.0},
	}
	const tolerance = 0.001
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := GraphMetrics{ExclusiveTransitiveCount: tt.exclusive}
			got := normalizeGraphImpact(g, tt.maxExclusive)
			if got < tt.want-tolerance || got > tt.want+tolerance {
				t.Errorf("normalizeGraphImpact(exclusive=%d, max=%d) = %f, want %f (±%f)",
					tt.exclusive, tt.maxExclusive, got, tt.want, tolerance)
			}
		})
	}
}

func TestNormalizeCouplingEffort_ZeroCounts(t *testing.T) {
	// Regression test for #181: when all coupling counts are zero and
	// IsUnused is false (no source analysis), effort should be 0 so that
	// difficulty is "trivial" — consistent with the IsUnused=true path.
	tests := []struct {
		name string
		c    CouplingAnalysis
		want float64
	}{
		{
			name: "no source data (all zeros, not unused)",
			c:    CouplingAnalysis{IsUnused: false},
			want: 0.0,
		},
		{
			name: "unused dep",
			c:    CouplingAnalysis{IsUnused: true},
			want: 0.0,
		},
		{
			// Formula (scoring.go): 0.4*logistic(1,5)+0.4*logistic(0,20)+0.2*logistic(0,10)
			// = 0.4*0.039166 + 0.4*0.017986 + 0.2*0.017986 ≈ 0.026458
			// Update this pin when normalizeCouplingEffort formula changes.
			name: "has imports but no calls",
			c:    CouplingAnalysis{ImportFileCount: 1},
			want: 0.026458,
		},
	}
	const tolerance = 0.001
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeCouplingEffort(tt.c)
			if got < tt.want-tolerance || got > tt.want+tolerance {
				t.Errorf("normalizeCouplingEffort() = %f, want %f (±%f)", got, tt.want, tolerance)
			}
		})
	}
}

func TestComputeImpactScore_UnusedZeroExclusive(t *testing.T) {
	// Regression test for #171: typical unused dep with 0 exclusive transitives
	// should produce a PriorityScore that can realistically exceed the
	// easy_wins threshold when health risk is non-trivial.
	tests := []struct {
		name       string
		healthRisk float64
		wantScore  float64
	}{
		{
			name:       "active project (low health risk)",
			healthRisk: 0.2,
			// unusedGraphWeight*0.1 + unusedHealthWeight*0.2 + unusedBaseOffset = 0.29
			wantScore: 0.29,
		},
		{
			name:       "review needed (moderate health risk)",
			healthRisk: 0.5,
			// unusedGraphWeight*0.1 + unusedHealthWeight*0.5 + unusedBaseOffset = 0.38
			wantScore: 0.38,
		},
		{
			name:       "EOL project (high health risk)",
			healthRisk: 0.9,
			// unusedGraphWeight*0.1 + unusedHealthWeight*0.9 + unusedBaseOffset = 0.50
			wantScore: 0.50,
		},
	}
	const tolerance = 0.001
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			graph := GraphMetrics{ExclusiveTransitiveCount: 0}
			coupling := CouplingAnalysis{IsUnused: true}
			health := HealthSignals{HealthRisk: tt.healthRisk}

			score := ComputeImpactScore(graph, coupling, health, 50)

			if score.PriorityScore < tt.wantScore-tolerance || score.PriorityScore > tt.wantScore+tolerance {
				t.Errorf("PriorityScore = %f, want %f (±%f)", score.PriorityScore, tt.wantScore, tolerance)
			}
		})
	}
}

func TestComputeSummary_EasyWinsWithNewScoring(t *testing.T) {
	// Verify that EasyWins and EstimatedRemovable are non-zero when
	// entries have scores above thresholds (which the new normalization enables).
	entries := []DietEntry{
		{
			Relation: RelationDirect,
			Coupling: CouplingAnalysis{IsUnused: true},
			Scores:   ImpactScore{Difficulty: DifficultyTrivial, PriorityScore: 0.8},
		},
		{
			Relation: RelationDirect,
			Coupling: CouplingAnalysis{ImportFileCount: 1},
			Scores:   ImpactScore{Difficulty: DifficultyEasy, PriorityScore: 0.35},
		},
		{
			Relation: RelationDirect,
			Coupling: CouplingAnalysis{ImportFileCount: 5},
			Scores:   ImpactScore{Difficulty: DifficultyModerate, PriorityScore: 0.25},
		},
		{
			Relation: RelationDirect,
			Scores:   ImpactScore{Difficulty: DifficultyTrivial, PriorityScore: 0.08},
		},
	}

	summary := ComputeSummary(entries, 100)

	if summary.EasyWins != 2 {
		t.Errorf("EasyWins = %d, want 2 (trivial@0.8 + easy@0.35)", summary.EasyWins)
	}
	if summary.EstimatedRemovable != 3 {
		t.Errorf("EstimatedRemovable = %d, want 3 (scores > 0.2)", summary.EstimatedRemovable)
	}
}

func TestComputeSummary_TypesPackagesAreNotEasyWins(t *testing.T) {
	qualifying := ImpactScore{Difficulty: DifficultyTrivial, PriorityScore: 0.65}
	tests := []struct {
		name          string
		entries       []DietEntry
		want          int
		wantUnused    int
		wantRemovable int
	}{
		{
			name: "npm type definitions excluded while other npm packages count",
			entries: []DietEntry{
				{Name: "foo", Ecosystem: "npm", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: false}, Scores: qualifying},
				{Name: "@types/foo", Ecosystem: "npm", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: true}, Scores: qualifying},
				{Name: "bar", Ecosystem: "npm", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: true}, Scores: qualifying},
			},
			// @types/foo is left out of Quick wins only; it is still unused
			// and still counted as estimated removable.
			want: 2, wantUnused: 2, wantRemovable: 3,
		},
		{
			name: "same prefix in another ecosystem still counts",
			entries: []DietEntry{
				{Name: "@types/foo", Ecosystem: "golang", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: true}, Scores: qualifying},
			},
			want: 1, wantUnused: 1, wantRemovable: 1,
		},
		{
			name: "npm names that only look like type definitions still count",
			entries: []DietEntry{
				{Name: "@typescript-eslint/parser", Ecosystem: "npm", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: true}, Scores: qualifying},
				{Name: "@types-x/y", Ecosystem: "npm", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: true}, Scores: qualifying},
				{Name: "types/foo", Ecosystem: "npm", Relation: RelationDirect, Coupling: CouplingAnalysis{IsUnused: true}, Scores: qualifying},
			},
			want: 3, wantUnused: 3, wantRemovable: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			summary := ComputeSummary(tt.entries, 0)
			if summary.EasyWins != tt.want {
				t.Errorf("EasyWins = %d, want %d", summary.EasyWins, tt.want)
			}
			if summary.UnusedDirect != tt.wantUnused {
				t.Errorf("UnusedDirect = %d, want %d", summary.UnusedDirect, tt.wantUnused)
			}
			if summary.EstimatedRemovable != tt.wantRemovable {
				t.Errorf("EstimatedRemovable = %d, want %d", summary.EstimatedRemovable, tt.wantRemovable)
			}
		})
	}
}

func TestComputeImpactScore_LifecycleScoreFloor(t *testing.T) {
	tests := []struct {
		name           string
		graph          GraphMetrics
		coupling       CouplingAnalysis
		health         HealthSignals
		wantMin        float64
		wantMax        float64
		wantDifficulty string // expected Difficulty classification
		wantFloor      bool   // expect score was clamped to lifecycleScoreFloor
	}{
		{
			name:     "EOL + hard difficulty gets floor",
			graph:    GraphMetrics{ExclusiveTransitiveCount: 5},
			coupling: CouplingAnalysis{ImportFileCount: 80, CallSiteCount: 523, APIBreadth: 115},
			health:   HealthSignals{HealthRisk: 0.8, IsEOL: true},
			// Without the floor this would be near-zero; with it, exactly 0.10.
			wantMin:        lifecycleScoreFloor,
			wantMax:        lifecycleScoreFloor + 0.001,
			wantDifficulty: DifficultyHard,
			wantFloor:      true,
		},
		{
			name:     "EOL + easy difficulty stays above floor naturally",
			graph:    GraphMetrics{ExclusiveTransitiveCount: 50},
			coupling: CouplingAnalysis{ImportFileCount: 1, CallSiteCount: 2, APIBreadth: 1},
			health:   HealthSignals{HealthRisk: 0.9, IsEOL: true},
			// Easy coupling: deterministic score ≈ 0.4793, well above 0.10 floor.
			wantMin:        0.479,
			wantMax:        0.480,
			wantDifficulty: DifficultyEasy,
		},
		{
			name:     "non-EOL + hard difficulty stays low (no floor)",
			graph:    GraphMetrics{ExclusiveTransitiveCount: 5},
			coupling: CouplingAnalysis{ImportFileCount: 80, CallSiteCount: 523, APIBreadth: 115},
			health:   HealthSignals{HealthRisk: 0.8, IsEOL: false},
			// Non-EOL hard deps should NOT get the floor — deterministic score ≈ 0.0058.
			wantMin:        0.005,
			wantMax:        0.006,
			wantDifficulty: DifficultyHard,
		},
		{
			name:     "Archived + hard difficulty gets floor",
			graph:    GraphMetrics{ExclusiveTransitiveCount: 5},
			coupling: CouplingAnalysis{ImportFileCount: 80, CallSiteCount: 523, APIBreadth: 115},
			health:   HealthSignals{HealthRisk: 0.8, MaintenanceStatus: MaintenanceStatusArchived},
			// Archived (not IsEOL) with hard difficulty should also get the floor.
			wantMin:        lifecycleScoreFloor,
			wantMax:        lifecycleScoreFloor + 0.001,
			wantDifficulty: DifficultyHard,
			wantFloor:      true,
		},
		{
			name:     "EOL + moderate difficulty above floor naturally",
			graph:    GraphMetrics{ExclusiveTransitiveCount: 30},
			coupling: CouplingAnalysis{ImportFileCount: 5, CallSiteCount: 20, APIBreadth: 10},
			health:   HealthSignals{HealthRisk: 0.7, IsEOL: true},
			// Deterministic score ≈ 0.1295, strictly above the 0.10 floor.
			wantMin:        0.129,
			wantMax:        0.130,
			wantDifficulty: DifficultyModerate,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			score := ComputeImpactScore(tt.graph, tt.coupling, tt.health, 100)

			if tt.wantFloor {
				if score.PriorityScore != lifecycleScoreFloor {
					t.Errorf("PriorityScore = %f, want exactly %f (floor)", score.PriorityScore, lifecycleScoreFloor)
				}
			} else {
				if score.PriorityScore < tt.wantMin {
					t.Errorf("PriorityScore = %f, want >= %f", score.PriorityScore, tt.wantMin)
				}
				if score.PriorityScore > tt.wantMax {
					t.Errorf("PriorityScore = %f, want <= %f", score.PriorityScore, tt.wantMax)
				}
			}
			if score.Difficulty != tt.wantDifficulty {
				t.Errorf("Difficulty = %s, want %s", score.Difficulty, tt.wantDifficulty)
			}
		})
	}
}

func TestNormalizeCouplingEffort_BlankImportSideEffect(t *testing.T) {
	// Regression test for #261: side-effect-only imports (Go blank import,
	// JS bare import, CJS bare require) should produce zero coupling effort.
	// Before the fix, ImportFileCount > 0 caused non-zero effort even when
	// there were no attributed API symbols/breadth for the dependency.
	tests := []struct {
		name string
		c    CouplingAnalysis
		want float64
	}{
		{
			name: "side-effect import with baseline call site",
			c: CouplingAnalysis{
				ImportFileCount: 1,
				CallSiteCount:   1,
				HasBlankImport:  true,
			},
			want: 0.0,
		},
		{
			// Formula (scoring.go): 0.4*logistic(2,5)+0.4*logistic(5,20)+0.2*logistic(3,10)
			// = 0.4*0.083173 + 0.4*0.047426 + 0.2*0.057324 ≈ 0.063704
			// Update this pin when normalizeCouplingEffort formula changes.
			name: "blank import with actual API usage should NOT be zero",
			c: CouplingAnalysis{
				ImportFileCount: 2,
				CallSiteCount:   5,
				APIBreadth:      3,
				HasBlankImport:  true,
			},
			want: 0.063704,
		},
		{
			// Formula (scoring.go): 0.4*logistic(1,5)+0.4*logistic(2,20)+0.2*logistic(0,10)
			// = 0.4*0.039166 + 0.4*0.026597 + 0.2*0.017986 ≈ 0.029902
			// Update this pin when normalizeCouplingEffort formula changes.
			name: "blank import with CallSiteCount=2 but no API breadth",
			c: CouplingAnalysis{
				ImportFileCount: 1,
				CallSiteCount:   2,
				HasBlankImport:  true,
			},
			want: 0.029902,
		},
	}
	const tolerance = 0.001
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeCouplingEffort(tt.c)
			if got < tt.want-tolerance || got > tt.want+tolerance {
				t.Errorf("normalizeCouplingEffort() = %f, want %f (±%f)", got, tt.want, tolerance)
			}
		})
	}
}

func TestComputeSummary_StaysAsIndirectCount(t *testing.T) {
	entries := []DietEntry{
		{
			Relation: RelationDirect,
			Graph:    GraphMetrics{IndirectVia: []string{"pkg:golang/other@v1.0.0"}},
			Scores:   ImpactScore{Difficulty: DifficultyEasy},
		},
		{
			Relation: RelationDirect,
			Graph:    GraphMetrics{}, // no IndirectVia → StaysAsIndirect() = false
			Scores:   ImpactScore{Difficulty: DifficultyTrivial},
		},
		{
			Relation: RelationDirect,
			Graph:    GraphMetrics{IndirectVia: []string{"pkg:golang/a@v1.0.0", "pkg:golang/b@v1.0.0"}},
			Scores:   ImpactScore{Difficulty: DifficultyHard},
		},
	}

	summary := ComputeSummary(entries, 50)

	if summary.StaysAsIndirectCount != 2 {
		t.Errorf("StaysAsIndirectCount = %d, want 2", summary.StaysAsIndirectCount)
	}
	if summary.TotalDirect != 3 {
		t.Errorf("TotalDirect = %d, want 3", summary.TotalDirect)
	}
}

// TestComputeImpactScore_UncountedImports pins how imports without any counted
// API use are rated as the number of importing files grows (#550).
func TestComputeImpactScore_UncountedImports(t *testing.T) {
	tests := []struct {
		name           string
		coupling       CouplingAnalysis
		wantEffort     float64
		wantDifficulty string
	}{
		{"side-effect import in 1 file", CouplingAnalysis{ImportFileCount: 1, CallSiteCount: 1, PlaceholderCallCount: 1, HasBlankImport: true}, 0, DifficultyTrivial},
		{"side-effect import in 2 files", CouplingAnalysis{ImportFileCount: 2, CallSiteCount: 2, PlaceholderCallCount: 2, HasBlankImport: true}, 0.044061, DifficultyEasy},
		{"side-effect import in 6 files", CouplingAnalysis{ImportFileCount: 6, CallSiteCount: 6, PlaceholderCallCount: 6, HasBlankImport: true}, 0.286781, DifficultyModerate},
		{"side-effect import in 19 files", CouplingAnalysis{ImportFileCount: 19, CallSiteCount: 19, PlaceholderCallCount: 19, HasBlankImport: true}, 0.410786, DifficultyModerate},
		{"side-effect import in 20 files", CouplingAnalysis{ImportFileCount: 20, CallSiteCount: 20, PlaceholderCallCount: 20, HasBlankImport: true}, 0.410789, DifficultyModerate},
		{"ordinary import with no counted call in 20 files", CouplingAnalysis{ImportFileCount: 20}, 0.410789, DifficultyModerate},
		{"side-effect import in 1 file and ordinary imports with no counted call in 5", CouplingAnalysis{ImportFileCount: 6, CallSiteCount: 1, PlaceholderCallCount: 1, HasBlankImport: true}, 0.286781, DifficultyModerate},
		{"side-effect import in 20 files and one counted call in another", CouplingAnalysis{ImportFileCount: 21, CallSiteCount: 21, PlaceholderCallCount: 20, APIBreadth: 1, HasBlankImport: true}, 0.414071, DifficultyModerate},
		{"side-effect import in 20 files and three counted calls in another", CouplingAnalysis{ImportFileCount: 21, CallSiteCount: 23, PlaceholderCallCount: 20, APIBreadth: 2, HasBlankImport: true}, 0.420750, DifficultyModerate},
		{"dot import and blank import in 1 file", CouplingAnalysis{ImportFileCount: 1, CallSiteCount: 1, PlaceholderCallCount: 1, HasBlankImport: true, HasDotImport: true}, 0.028016, DifficultyEasy},
		{"dot import in 3 files and blank import in 1", CouplingAnalysis{ImportFileCount: 4, CallSiteCount: 4, PlaceholderCallCount: 4, HasBlankImport: true, HasDotImport: true}, 0.143269, DifficultyEasy},
	}
	const tolerance = 1e-5
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ComputeImpactScore(GraphMetrics{}, tt.coupling, HealthSignals{}, 1)
			if math.Abs(got.CouplingEffort-tt.wantEffort) > tolerance {
				t.Errorf("CouplingEffort = %f, want %f", got.CouplingEffort, tt.wantEffort)
			}
			if got.Difficulty != tt.wantDifficulty {
				t.Errorf("Difficulty = %q, want %q", got.Difficulty, tt.wantDifficulty)
			}
		})
	}
}
