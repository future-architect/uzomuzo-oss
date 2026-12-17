package analysis

// ExistenceStatus names what the public registry answered about a package.
type ExistenceStatus string

const (
	// ExistenceFound means the registry returned the package.
	ExistenceFound ExistenceStatus = "found"
	// ExistenceNotFound means the registry host that was asked answered HTTP
	// 404, or returned an npm packument whose every version was unpublished.
	ExistenceNotFound ExistenceStatus = "not_found"
	// ExistenceUnknown means a lookup was sent and gave no clear answer: any
	// status other than 200 or 404, a timeout, a response that could not be
	// read, a scan cancelled while the request was in flight, a 404 or 200 from
	// a host the request was redirected to, or a response naming another
	// package (npm: also none). A scan cancelled before any request leaves the
	// existence absent instead.
	ExistenceUnknown ExistenceStatus = "unknown"
)

// Existence sources: the public registry host that answered.
const (
	// ExistenceSourceNpm is the npm public registry.
	ExistenceSourceNpm = "registry.npmjs.org"
	// ExistenceSourcePyPI is the Python Package Index.
	ExistenceSourcePyPI = "pypi.org"
)

// Existence records whether a public registry has the package, whatever
// version was asked for. It is recorded apart from Analysis.Error and does not
// change the verdict. A nil pointer means no lookup was sent: an ecosystem
// other than npm or PyPI, a namespaced PyPI PURL, an unwired client, a scan
// cancelled before the request, or GitHub URL input that did not resolve to an
// npm or PyPI package. See ADR-0043.
type Existence struct {
	// Status is ExistenceFound, ExistenceNotFound or ExistenceUnknown.
	Status ExistenceStatus
	// Source is the registry host that was asked, such as ExistenceSourceNpm.
	Source string
}

// ObserveExistence records one registry answer. When several lookups answer
// for the same analysis, found beats not_found and not_found beats unknown,
// so the result does not depend on which lookup finishes first. A nil
// receiver or an unrecognized status is a no-op.
func (a *Analysis) ObserveExistence(status ExistenceStatus, source string) {
	if a == nil || existenceRank(status) == 0 {
		return
	}
	if a.Existence != nil && existenceRank(a.Existence.Status) >= existenceRank(status) {
		return
	}
	a.Existence = &Existence{Status: status, Source: source}
}

// existenceRank orders the statuses for ObserveExistence; 0 is not a status.
func existenceRank(s ExistenceStatus) int {
	switch s {
	case ExistenceFound:
		return 3
	case ExistenceNotFound:
		return 2
	case ExistenceUnknown:
		return 1
	}
	return 0
}
