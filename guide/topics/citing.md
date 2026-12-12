# Citing sources

A fact someone may rely on needs a source.

**Register the source once.** `put_source` takes a short, stable key and a title, and whatever else is known: a URI, the host's own reference, a version. Putting a key that is already registered is safe. It updates the title and metadata, fills in what was left empty, and changes nothing else.

Inline citations render as compact numbered badges matching the Sources list, with the source title and locator shown on hover and in the citation popover. For a long document title, set `metadata.short_title` to a recognizable label such as `Q2 2026 10-Q`. The Sources list displays the full title.

**One key, one document.** A key names one version of one document, for good. Old revisions cite it, and they must go on pointing at what their author read. So a URI, a reference or a version cannot be changed once set: the call fails with `source_mismatch` and shows what is stored. When a document is restated or reissued, register the new one under a new key, such as `acme-10k-2025-a`, and move the claims that changed to the new citation.

**Cite in the body** with `[@key, locator]`, placed after the claim it supports:

```markdown
North Field produced 41 kboe/d in 2025 [@acme-10k-2025, p. 34].
```

The locator says where in the source: a page, a section, a table. Several sources go in one bracket: `[@a, p. 3; @b]`.

**Register the passage when you can point at it.** One filing supports many claims. `put_passage` gives the passage behind a claim a key of its own, inside a registered source: a locator a person can follow, and the passage's exact words as `quote`, or the `external_ref` of a highlight saved in the system the document came from. Add a `uri` when there is a lasting link that opens the passage itself. Then cite the passage's key with no locator:

```markdown
One customer was 14% of revenue [@acme-10k-2025/customer-concentration].
```

A reader of that claim opens the passage, and still has the document. By convention a passage's key is its source's key, a slash, and a few words. Before you register one, list the source's passages with `wiki_read` (`source`, and `list` set to `passages`) and cite one that is already there. `[@key, locator]` stays right for a claim you cannot pin to a passage.

**One key, one piece of evidence.** A passage keeps its source, quote and reference as a source keeps its document. Putting it again with the same evidence is safe, and can fill in what was empty or correct the locator. Other words under the same key fail with `source_mismatch`. When a figure is restated, register the new passage under a new key and cite that, so old revisions still show what they relied on.

**Repair a link once.** When the link that opens a passage breaks or moves, `set_passage_uri` gives it the new one, or removes it with `remove`. Every citation of the passage follows, in every page, and no page gets a new revision. Putting a passage again never changes a link that is set.

**Cite relations directly.** `add_relation` takes `citations` as a list of keys, of sources or passages, with a locator where one helps. A relation with no citation is accepted and reported as a problem to fix.

**Put the source first.** In one change, `put_source` comes before `put_passage`, and both before the operation that cites them.

## An example, start to finish

One `wiki_change` registers a filing and two passages, then cites them. Use the page ID and revision from your own `wiki_read` in place of the example values.

```json
{
  "reason": "Record customer concentration and debt maturities from Acme's 2025 10-K",
  "operations": [
    {"put_source": {"key": "acme-10k-2025", "title": "Acme 2025 Form 10-K",
      "uri": "https://example.com/filings/acme-10k-2025"}},
    {"put_passage": {"key": "acme-10k-2025/customer-concentration", "source": "acme-10k-2025",
      "locator": "Note 10, Concentrations",
      "quote": "One customer accounted for 14% of revenue.",
      "prefix": "In 2025, ", "suffix": " No other customer exceeded 10%.",
      "external_ref": "highlight:4821", "version": "sha256:9f2c...",
      "uri": "https://example.com/h/3px"}},
    {"put_passage": {"key": "acme-10k-2025/debt-maturities", "source": "acme-10k-2025",
      "locator": "Note 7, Debt", "quote": "The term loan matures in March 2029."}},
    {"edit_page": {"page": "companies/acme", "expected_page_id": "01943a9c-1c00-7000-8000-000000000001", "expected_revision": 4, "edits": [
      {"append": {"section": "Customers",
        "text": "One customer was 14% of 2025 revenue [@acme-10k-2025/customer-concentration]."}},
      {"append": {"section": "Debt",
        "text": "The term loan matures in March 2029 [@acme-10k-2025/debt-maturities]."}}]}}
  ]
}
```

The first passage has a direct link. For the second, open the filing and use the locator “Note 7, Debt”. If the first link moves, this operation updates it for every citation.

```json
{"set_passage_uri": {"passage": "acme-10k-2025/customer-concentration", "uri": "https://example.com/highlights/4821"}}
```

To read what a citation points at, call `wiki_read` with `source` set to its key. A passage's key returns the passage under `registered_passage`, inside the source it is part of, so both links are there. With a source's key and a `locator`, the cited text is returned when the host can resolve it.
