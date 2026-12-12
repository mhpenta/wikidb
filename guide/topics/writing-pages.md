# Writing pages

**One subject, one page.** Before creating a page, call `wiki_find` with `name` for the title and for each other name you know. If the subject has a page, edit it. If the page was archived, bring it back with `unarchive_page`. `create_page` refuses a title or alias that another page has; set `allow_duplicate_name` only when it really is a different subject with the same name.

**Slugs** are lower-case, with parts separated by `/`: `companies/acme`, `assets/north-field`. Pick the first part to match how the wiki already groups its pages.

**Give every page a summary and its aliases.** The one-line summary is what lists and search results show. Aliases are how the next agent finds the page under another name.

**Write what the subject is, not what the document says.** A page is a synthesis. State the fact, cite it, and link to the pages it involves. Do not paste long passages from sources: a wiki that repeats its sources is larger than them and no easier to use.

**Link as you write.** `[[slug]]` links to a page, `[[slug|label]]` shows other text, and `[[slug#heading]]` points at a section. A link to a page that does not exist yet is allowed and is reported as a wanted page.

**Keep pages short enough to read.** A long page is returned as an outline, and readers fetch one section at a time. Use headings so that works, and split a subject that has outgrown its page into linked pages.

**Edit with the smallest edit that does the job.**

- `append` adds text at the end of the body or of one section. A list item joins the list above it.
- `replace_text` swaps one exact piece of text. The old text must appear exactly once, so include enough around it. Supply `new` as a string. Use `""` for deletion.
- `replace_section` rewrites everything under one heading. Supply `content` as a string. Use `""` to clear the section and keep its heading.
- `set_body` replaces the whole body. Use it last.

**When a fact changes, say so.** Do not silently overwrite a figure. Write the new one with its date and source, and note what it replaced. When two sources disagree and neither is plainly a correction, keep both and say that they conflict.

**Properties** hold structured facts, such as a ticker. If the page kind has a schema, `wiki_overview` shows it, and `set_properties` replaces the whole object. Set it to `null` to clear the properties.
