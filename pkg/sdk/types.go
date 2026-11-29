// Package sdk provides a stable Go client for the Xift search daemon.
//
// The package is intentionally independent of Xift's internal packages: every
// exported type is made of standard-library types or types declared here, so
// external modules can depend on it without reaching into internal/.
package sdk

import "time"

// Options configures Dial.
type Options struct {
	// Endpoint overrides the daemon IPC endpoint. Empty selects the per-user
	// default endpoint.
	Endpoint string
	// ClientName identifies this client during the protocol handshake.
	// Empty selects "xift-sdk".
	ClientName string
}

// SortOrder controls how search results are ordered.
type SortOrder string

const (
	SortRelevance SortOrder = "relevance"
	SortName      SortOrder = "name"
	SortSize      SortOrder = "size"
	SortMTime     SortOrder = "mtime"
)

// Highlight marks a matched byte range [Start, End) in a file name.
type Highlight struct {
	Start int
	End   int
}

// FileRow is one file or directory search result.
type FileRow struct {
	Path       string
	Name       string
	IsDir      bool
	Size       int64
	ModTime    time.Time
	Score      float64
	Highlights []Highlight
}

// SearchFilesRequest describes a metadata search.
type SearchFilesRequest struct {
	Query  string
	Limit  int
	Offset int
	Sort   SortOrder
	Desc   bool
}

// SearchFilesResult is the outcome of a metadata search.
type SearchFilesResult struct {
	Query     string
	Total     int
	Returned  int
	Offset    int
	Limit     int
	Truncated bool
	Warnings  []string
	Rows      []FileRow
}

// RecentFilesRequest describes a recent-files lookup.
type RecentFilesRequest struct {
	Limit      int
	Days       int
	PathPrefix string
}

// RecentFilesResult is the outcome of a recent-files lookup.
type RecentFilesResult struct {
	Total     int
	Returned  int
	Days      int
	Truncated bool
	Rows      []FileRow
}

// SearchContentRequest describes a full-text content search.
type SearchContentRequest struct {
	Query        string
	Limit        int
	ContextLines int
}

// ContentMatch is one matching line inside a file.
type ContentMatch struct {
	Line    int
	Column  int
	Snippet string
}

// ContentHit groups the matches found in one file.
type ContentHit struct {
	Path    string
	Name    string
	Size    int64
	ModTime time.Time
	Matches []ContentMatch
}

// SearchContentResult is the outcome of a content search.
type SearchContentResult struct {
	Query     string
	Truncated bool
	Warnings  []string
	Hits      []ContentHit
}

// DaemonStatus reports daemon health and counters.
type DaemonStatus struct {
	ProtocolVersion uint16
	LiveCount       uint64
	ActiveSessions  uint32
	RejectedConns   uint64
}
