// Package wiki is the domain of an agent-maintained wiki: pages, revisions, links,
// typed relations, sources, and the atomic changes that write them. It also holds
// the contracts a host supplies: Store, Authorizer, SourceResolver and SearchProvider.
//
// Service holds the rules. Its Apply turns a Change into one commit: it resolves
// slugs, applies edits, reads links and citations from each new body, checks the
// change against the wiki, and hands the store rows to write in one transaction.
// Its reads answer what an agent asks of a wiki: Overview, Find, Read, History,
// Diff and Changes.
//
// The package knows nothing about any subject. A host gives pages and relations
// meaning by registering page kinds and relation types.
package wiki
