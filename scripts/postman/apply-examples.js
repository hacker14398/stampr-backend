#!/usr/bin/env node
//
// apply-examples.js — inject OpenAPI request-body examples into a generated
// Postman collection.
//
// Why this exists: openapi-to-postmanv2 renders request bodies as indicative
// type tokens (`<string>`, `<email>`, ...) and ignores the `example` values in
// the spec. This step rewrites each request body with the canonical example
// declared at requestBody.content["application/json"].example in openapi.yaml,
// so the Postman collection ships with real, runnable sample data.
//
// Usage: node apply-examples.js <openapi.yaml> <collection.json>
// The collection file is rewritten in place. Exits non-zero if the spec
// declares request examples but none matched a request (a sign of drift).

const fs = require("fs");
const yaml = require("js-yaml");

const [specPath, collPath] = process.argv.slice(2);
if (!specPath || !collPath) {
  console.error("usage: node apply-examples.js <openapi.yaml> <collection.json>");
  process.exit(2);
}

const spec = yaml.load(fs.readFileSync(specPath, "utf8"));
const coll = JSON.parse(fs.readFileSync(collPath, "utf8"));

// Map "POST /api/v1/auth/signup" -> example object, from the spec.
const examples = {};
for (const [path, ops] of Object.entries(spec.paths || {})) {
  for (const [method, op] of Object.entries(ops || {})) {
    const ex = op?.requestBody?.content?.["application/json"]?.example;
    if (ex !== undefined) examples[`${method.toUpperCase()} ${path}`] = ex;
  }
}

// Reconstruct the request path from a Postman URL, dropping host variables
// like {{baseUrl}} so it lines up with the OpenAPI path.
function pathFromUrl(url) {
  if (!url) return "";
  let segs = Array.isArray(url.path)
    ? url.path
    : String(url.raw || "").split("?")[0].split("/");
  segs = segs.filter((s) => s && !/^\{\{.*\}\}$/.test(s));
  return "/" + segs.join("/");
}

let replaced = 0;
function walk(items) {
  for (const it of items || []) {
    if (it.item) walk(it.item);
    const req = it.request;
    if (req?.body?.mode === "raw") {
      const key = `${(req.method || "").toUpperCase()} ${pathFromUrl(req.url)}`;
      if (key in examples) {
        req.body.raw = JSON.stringify(examples[key], null, 2);
        req.body.options = { ...(req.body.options || {}), raw: { language: "json" } };
        replaced++;
      }
    }
  }
}
walk(coll.item || coll.collection?.item);

fs.writeFileSync(collPath, JSON.stringify(coll, null, 2));

const declared = Object.keys(examples).length;
console.log(`Applied ${replaced}/${declared} request body example(s).`);
if (declared > 0 && replaced === 0) {
  console.error("error: spec declares request examples but none matched a request");
  process.exit(1);
}
