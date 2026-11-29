// Package querymsg holds wire-visible query warning strings shared by the
// query engine, the SDK, and CLI consumers. It has no dependencies so the SDK
// can use the constants without linking the query engine.
package querymsg

const (
	// ContentDisabledWarning is emitted when a content: filter cannot run
	// because no L2 content index is configured.
	ContentDisabledWarning = "content: full-text search is not enabled (no L2 whitelist configured); content filters were ignored and the result is empty"
	// ContentInDirWarning is emitted when content: is combined with in: scoping.
	ContentInDirWarning = "content: full-text search is not supported together with in: scoped queries; the result is empty"
	// ContentShortTermWarning is emitted when a content: term is too short for
	// the L2 trigram index.
	ContentShortTermWarning = "content: search terms shorter than 3 characters cannot use the L2 trigram index; the result is empty"
)
