# LinkedIn — profile + company extraction

`https://www.linkedin.com` — agent-edited skill. Drift commands read
`selectors.yaml`; extraction reads `extract-person.js` and `extract-company.js`.

## URL routing

| Path prefix | Extractor |
|---|---|
| `/in/<slug>/` | `extract-person.js` |
| `/sales/lead/<slug>/` | `extract-person.js` |
| `/company/<slug>/` | `extract-company.js` |
| `/sales/company/<slug>/` | `extract-company.js` |

The Go-side `ExtractLinkedIn` helper does the URL→extractor routing
and assembles the typed `LinkedInResult` envelope. Direct callers can
use `RunExtractor("linkedin", "person")` / `…("linkedin", "company")`
to skip the envelope and get raw JS output.

## Trap: signed-out sessions

A signed-out session can get a sign-in page in place of the profile, and the
selectors then find no match. When the drift check fails for each selector at
once, check that the session is signed in.

## Trap: profile-name selectors drift

`extract-person.js` tries `h1.text-heading-xlarge` first, then alternative
selectors for other page layouts. When you find another layout, add its
selector to the `firstText([...])` list.
