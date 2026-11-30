# GitHub

`https://github.com` — public data. The browser skill reads the trending
page. For repository metadata, profiles, search, releases, issues and file
contents, use the GitHub REST API
([docs.github.com/en/rest](https://docs.github.com/en/rest)) in place of a
browser.

## Files in this skill

- `extract.js` — default extractor: the repository cards on `/trending` and
  `/trending/<language>`. It returns name, URL, stars, stars in the period,
  forks, language and description for each card. Run it after the cards
  render: in a session, `snapref exec <session> wait article.Box-row` waits
  for them.
- `selectors.yaml` — drift probes for the trending cards, the signed-in
  probe (`meta[name="user-login"]`) and the star and unstar forms.
