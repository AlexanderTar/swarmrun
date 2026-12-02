// Shared by the rendered site tests: builds the site into its own temp directory (the site
// tests run in parallel processes, and a shared site/dist would be deleted under one of
// them) and serves it on a free local port.
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { tmpdir } from "node:os";

const ROOT = new URL("..", import.meta.url).pathname;
const TYPES = { ".css": "text/css", ".woff2": "font/woff2" };

export async function buildAndServe(prefix) {
  const dist = mkdtempSync(`${tmpdir()}/${prefix}-`);
  execFileSync("sh", [`${ROOT}site/build.sh`], { stdio: "pipe", env: { ...process.env, DIST: dist } });
  const server = createServer(async (req, res) => {
    const path = new URL(req.url, "http://x").pathname;
    try {
      const ext = path.slice(path.lastIndexOf("."));
      res.setHeader("content-type", TYPES[ext] ?? "text/html");
      res.end(await readFile(`${dist}${path === "/" ? "/index.html" : path}`));
    } catch {
      res.statusCode = 404;
      res.end();
    }
  }).listen(0, "127.0.0.1");
  await new Promise((r) => server.once("listening", r));
  return {
    dist,
    origin: `http://127.0.0.1:${server.address().port}`,
    close() {
      server.close();
      rmSync(dist, { recursive: true, force: true });
    },
  };
}
