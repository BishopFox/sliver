# Sliver Docs

The source code for the Sliver documentation site.

### Developers

To run the documentation site locally first install the dependencies and then run the `dev` npm script:

```bash
npm install
npm run dev
```

Markdown is compiled into JSON for the site. `npm run dev` watches Markdown files and regenerates this content automatically.

### Terminal recordings

The [recording inventory](RECORDINGS.md) lists the current landing-page clips and original capture dates and Sliver versions. The site generates captions from each local recording at build time. Captures with a `sliver_revision` header also use their recorded terminal dimensions. After replacing a recording, rerun `npm run prebuild` or restart the development server to refresh its caption and dimensions.

### EVA mode

The site opens in EVA mode by default. Use the **EVA** button to switch to the classic design or back.
The browser saves this choice separately from the classic light or dark preference.
The adapted [EVA-UI components](https://www.ff.bio/ui/evangelion) live in
`components/evangelion`, with the site layout in `components/eva` and `styles/eva.css`.

With the site running locally, run the browser checks from this directory.

```bash
npx playwright install chromium
npx playwright test __tests__/eva-mode.spec.ts
```

The checks use `http://localhost:3000` by default. Set `PLAYWRIGHT_BASE_URL` to test a static export.

### Offline Docs

To run your own copy of the documentation first install the dependencies and then run the `offline` npm script:

```bash
npm install
npm run offline
```

The resulting `www.zip` contains the static site in `out/`. Serve that directory at the origin root. The site requests `/docs.json`, `/tutorials.json`, and other assets using root-relative URLs. Hosting under a subpath requires server rewrites for those paths.

```bash
unzip -o www.zip
cd out/
python3 -m http.server 8000
```

Then open your browser to `http://localhost:8000/` to view the documentation.
