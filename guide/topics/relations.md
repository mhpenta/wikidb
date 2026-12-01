# Relations

A link says "see also". A relation states a fact about the world: Acme owns half of North Field since 2019. Relations are typed, dated and cited, and they are how a reader moves between subjects with confidence.

**Use the types this wiki defines.** `wiki_overview` lists them, with the page kinds each allows at its ends. Direction matters: `owns` runs from the owner to the thing owned. If you have it backwards, the error says to swap the ends. A symmetric type, such as a partnership, reads the same both ways and is stored once.

**Both pages must exist.** Create them earlier in the same change if they do not.

**Say when it held.** `valid_from` and `valid_to` are days in the world, not the day you wrote it down. Leave a date out when it is not known.

**A relation is never edited.** To correct one, end it and add another in the same change:

- The fact stopped being true: `end_relation` with `valid_to`.
- The wiki was wrong: `end_relation` with `retracted`.

Name the relation by `id`, or by `type`, `from` and `to` when only one current relation matches.

**Current means not ended in the wiki.** A relation with a `valid_to` in the past that nobody ended is still listed as current. Read the dates. To see everything, ended and retracted relations included, call `wiki_read` with `list` set to `relations` and `include_ended`.

**To ask what held on a day, use `as_of`.** `wiki_read` with `list` set to `relations` and `as_of` set to a day returns the relations that held then: ones since ended are included, and retracted ones never are. `valid_from` is the first day a relation held and `valid_to` is the first day it no longer did, so a sale dated 30 June gives the seller's relation `valid_to` 30 June and the buyer's `valid_from` 30 June, and each day has one owner. A relation with no start date counts as having begun. One that was ended with no date is listed up to the day its end was recorded, since it may have held until then.
