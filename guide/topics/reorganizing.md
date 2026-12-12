# Reorganizing

A wiki drifts: subjects get two pages, links point at pages nobody wrote, pages lose their way in. `wiki_overview` counts these, and `wiki_find` with `problem` lists them.

- **`wanted`**: slugs that pages link to and no page has. Either write the page, or fix the link. A link written as a title, such as `[[North Field]]`, is the usual cause.
- **`orphans`**: pages nothing leads to. Link to them from the pages that should mention them, relate them, or archive them.
- **`uncited_relations`**: relations with no source. End each and add it again with its citation, in one change.

**Keep the home page.** Every reader starts at the page `wiki_overview` returns under `home`. It should say in a few lines what the wiki covers, and link to the main pages or to pages that list them, so that a newcomer reaches most of the wiki by following links. When `home` is `missing` and the wiki has more than a handful of pages, create a page at that slug, of whichever kind fits best. When you add a page a newcomer should know about, link it from the home page or from a page the home page links to. It is read at the start of every session, so keep it short and move detail into the pages it links to.

**Two pages for one subject.** Choose the page to keep. Move what is worth keeping into it with edits, end the other page's relations and add them again on the kept page, then archive the other page. Do it in one change, so readers never see half of it.

**Moving a page** gives it a new slug. The old slug keeps working as a redirect, so links do not break. A slug freed by a move can be given to another page only in a later change. Reusing it redirects old links to the new owner. From then on, edits to the new owner require its `expected_page_id`, even if it moves again.

**Archiving** hides a page from lists and search and keeps its history. The result warns when other pages still link to it or it still has current relations.

**Check before a large change.** Set `dry_run` on `wiki_change`. Nothing is written, and the result's `preview` shows a diff of each page and the relations that would be added and ended, beside the warnings. Read it before you make the change, and show it to whoever has to approve a rewrite.

**Work on what you have read.** Reorganizing rewrites other writers' work. Read each page first, send the page ID and revision you read with each edit, and when an edit conflicts, read what changed before trying again.
