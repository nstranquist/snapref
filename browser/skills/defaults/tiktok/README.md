# TikTok — like/comment/share extraction

`https://www.tiktok.com` — drift-focused skill. The extractor returns parsed
counts and the handle from the URL.

## Trap: counts use suffix encoding

TikTok shows counts such as `12.3K` and `1.2M`. `extract.js` parses the `K`,
`M` and `B` suffixes with its `parseCount` helper. Add a suffix to `mult` when
a locale uses another one.
