# Report pages: what the v0.4.0 reviews left open

Three reviewers tried to make a key, a click or a saved note answer the wrong question. What they found
that v0.3.4 would not have done is fixed in v0.4.0, and so are the serious older faults. These are left.
None is worse than in v0.3.4.

- **A draft can come back in another question.** Browsers fill fields by their order, so a note or a tick
  that was not sent can move if questions were added or answered meanwhile. Firefox does it after "report
  updated, tap to reload", and every browser after Back from another page. A name for each field that comes
  from its question may be enough for Chrome and Safari. `autocomplete="off"` stops it everywhere, but then
  drafts are lost.
- **A change in the first two seconds after a page was loaded** is only shown with the next change
  (`live.js`, `check`). An answer to the old words is still refused.
- **Back to a report from another page** highlights the first open question if the address names no place.
- **The phone's contents drawer** gives the focus back to the menu button, so Enter opens it again.
- **Command-click on a contents link** leaves the focus on the link, so Enter follows it.
- **A screen reader** starts at the top after an answer that was given from a notification.
- **Escape that only cancels a word of an input method** ends the search.
- **A waiting report with damaged answers** says only "Not saved. Try again."
