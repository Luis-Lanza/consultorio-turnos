import test from "node:test"
import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { createRequire } from "node:module"
import ts from "typescript"
import { renderToStaticMarkup } from "react-dom/server"

const require = createRequire(import.meta.url)
const source = readFileSync(new URL("./StaffNavigation.tsx", import.meta.url), "utf8")
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { jsx: ts.JsxEmit.ReactJSX, module: ts.ModuleKind.CommonJS },
})
const exports = {}
new Function("require", "exports", outputText)(
  name => name.endsWith(".css") ? undefined : require(name), exports,
)

for (const [path, title] of [["/personal", "Atención"], ["/reportes", "Reportes"], ["/respaldos", "Respaldos"]]) {
  test(`${title}: selected route is marked, all three navigation destinations remain available`, () => {
    const html = renderToStaticMarkup(exports.StaffNavigation({ path }))
    assert.equal((html.match(/aria-current="page"/g) ?? []).length, 1)
    const links = [...html.matchAll(/<a\b([^>]*)>(.*?)<\/a>/gs)]
    assert.equal(links.length, 3)
    assert.deepEqual(links.map(link => /href="([^"]+)"/.exec(link[1])[1]), ["/personal", "/reportes", "/respaldos"])
    const selected = links.find(link => link[1].includes('aria-current="page"'))
    assert.ok(selected[1].includes(`href="${path}"`))
    assert.ok(selected[2].includes(title))
    assert.ok(html.includes('aria-label="Secciones del personal"'))
    assert.ok(!html.includes("↗"))
  })
}
