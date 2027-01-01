# MoltenPour Index search audit

Checked 1 January 2027 on the existing working tree of `fix/moltenpour-improvements` at `df2ffba`. Local measurements include the uncommitted intro, tilt and collection work already present before this audit.

## What a visitor could find

The [production homepage](https://moltenpour.fly.dev/) returned 200 without redirecting. This matches the Fly app name and the public origin in the local `origin/main` reference at `5803ae0`. The [public configuration](https://moltenpour.fly.dev/api/config) and rendered schedule agreed on a free Sample and checkout for Measure and Draught. The remaining three tiers appeared withdrawn. The audit branch initially predated checkout. The delivery branch includes the checkout implementation from current main. No payment was attempted.

The raw page had an empty React root and the title “MoltenPour”. It lacked a description, canonical, sharing metadata, preview image and structured data. The rendered heading “The Molten Pour” and ledger labels gave little explanation of the result. Navigation switched views through buttons. The live footer linked to an advertiser, with no internal guide. The homepage, robots file, sitemap and an unknown path returned identical HTML with status 200.

## Public surface after the change

| Request | Expected behavior from the Go build |
| --- | --- |
| `/` | Sole sitemap entry. The opening explains how to pour before JavaScript loads. The interactive vessel requires JavaScript. Six answers remain in HTML below the ceremony. |
| `/index.html` | Redirects to the root. |
| `/#guide`, `/#ceremony` | Same document. Collection and certificate controls continue to switch React state without creating public URLs. |
| `/?checkout=success&order=…`, `/?checkout=cancel&order=…` | Serve the app and retain query parameters. All root queries get noindex and private, no-store caching, including tracking URLs. The app processes these returns through the existing checkout flow. |
| `/proof.html` including `?record=…` | Print tool with noindex and private, no-store caching. |
| `/api/…` | Noindex. Owner cookies still control access. A stranger requesting an existing pour gets 404. |
| `/robots.txt`, `/sitemap.xml`, `/llms.txt`, `/sample-sigil.png` | Public Vite files copied into the container build. The card uses the synthetic Common proof sigil. |
| Missing files, directories and invented view paths | 404. Existing hashed assets retain immutable caching. |

The wildcard crawler rule leaves pages and resources readable so crawlers can see noindex headers. Access control stays in the API. No training-specific restriction was introduced. A future decision on training can be made independently of search access. See [Google’s AI search guidance](https://developers.google.com/search/docs/fundamentals/ai-optimization-guide), [Google’s noindex guidance](https://developers.google.com/search/docs/crawling-indexing/block-indexing), [Bingbot guidance](https://www.bing.com/webmasters/help/how-to-report-an-issue-with-bingbot-25c19802) and [OpenAI’s crawler controls](https://developers.openai.com/api/docs/bots). The optional llms.txt points to the homepage. The WebSite and WebPage graph makes no offer or FAQ rich-result claims.

## Mobile lab observations

Median of three fresh Chrome contexts per version, local Vite production output served by Go with disposable SQLite files. The viewport was 390 × 844 at 2× density with touch, normal motion, 4× CPU slowdown, 150 ms latency and 1.6 Mbps down. PerformanceObserver recorded paint times and layout shifts without recent input through 8.5 seconds after load.

| Metric | Before | After |
| --- | ---: | ---: |
| First contentful paint | 1.524 s | 0.452 s |
| Largest contentful paint | 3.168 s | 3.148 s |
| Sum of layout shifts | 0.235 | 0.007 |

Earlier text and more stable controls account for the useful changes. The last paint difference is too small to draw conclusions. The roughly 532 kB Three.js chunk remains lazy and is still a cost on the animated path. These are short lab observations. Field Core Web Vitals were unavailable.

## Follow-up by visitor intent

- **Try the experience** — Test “virtual molten metal pour” against actual search impressions and ceremony starts.
- **Understand the art** — If “interactive generative art” attracts visitors, illustrate how two different pours shape two sample sigils.
- **Keep a record** — For “Certificate of Waste” queries, consider a labeled sample sheet with A4 print guidance.

After a separately authorized release, recheck public headers, the card URL and crawler files, inspect the homepage in Google Search Console and Bing Webmaster Tools, and check indexing and field data when available.
