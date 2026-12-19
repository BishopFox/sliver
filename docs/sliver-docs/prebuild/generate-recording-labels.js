const fs = require("fs/promises");
const path = require("path");

// Read the local casts at build time so a caption never requires playing or
// downloading the recording. The cast header's "version" is the file format.
module.exports = async function generateRecordingLabels() {
  const directory = path.join("public", "asciinema");
  const labels = {};
  const sizes = {};
  for (const name of (await fs.readdir(directory)).sort()) {
    if (!name.endsWith(".cast")) continue;
    const cast = await fs.readFile(path.join(directory, name), "utf8");
    const header = JSON.parse(cast.slice(0, cast.indexOf("\n")));
    // A terminal color escape can end in "m" immediately before "Server".
    const version = cast.match(/Server (v\d+\.\d+\.\d+)\b/)?.[1];
    const date = header.timestamp
      ? new Date(header.timestamp * 1000).toISOString().slice(0, 10)
      : null;
    const source = version ? `Sliver ${version}` : "Sliver version unknown";
    labels[`/asciinema/${name}`] = header.title
      ? header.title
      : [source, date].filter(Boolean).join(" · ");
    if (header.sliver_revision) {
      sizes[`/asciinema/${name}`] = { cols: String(header.width), rows: String(header.height) };
    }
  }

  const output = path.join("util", "__generated__");
  await fs.mkdir(output, { recursive: true });
  await fs.writeFile(path.join(output, "recording-labels.json"), JSON.stringify(labels));
  await fs.writeFile(path.join(output, "recording-sizes.json"), JSON.stringify(sizes));
};
