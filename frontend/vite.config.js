import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import { markSVG } from "./src/lib/brandmark.js";

// The Concord mark in index.html (the favicon and the boot screen), from its
// one source, src/lib/brandmark.js: the page's first frame wears the same
// mark as every screen after it.
function brandMark() {
  return {
    name: "concord-brand-mark",
    transformIndexHtml(html) {
      const favicon = "data:image/svg+xml," + encodeURIComponent(markSVG({ id: "f", xmlns: true }));
      return html
        .replace("%CONCORD_FAVICON%", favicon)
        .replace(/<!--concord-mark:[^>]*-->/, markSVG({ id: "boot-mark", attrs: 'aria-hidden="true"' }));
    },
  };
}

// Every dynamic import goes through the gate in src/lib/lazygate.js, which
// api.js closes while it cannot prove the port is still its core: a lazy
// chunk fetched from a squatter on the port would run inside the page, next
// to the key. Applied after Svelte has compiled, so components are covered.
// The gate is called as a property of globalThis so the minifier keeps its
// name, and keydoor.test.mjs can check the build for any import() outside it;
// a gate that is missing at run time throws, so the import fails closed.
function lazyGate() {
  return {
    name: "concord-lazy-gate",
    transform(code, id) {
      if (id.startsWith("\0") || !code.includes("import(")) return null;
      let ast;
      try {
        ast = this.parse(code);
      } catch {
        return null;
      }
      const edits = []; // [offset, text]
      const walk = (node) => {
        if (!node || typeof node.type !== "string") return;
        if (node.type === "ImportExpression") edits.push([node.start, "globalThis.__concordLazyGate(() => "], [node.end, ")"]);
        for (const k in node) {
          const v = node[k];
          if (Array.isArray(v)) v.forEach(walk);
          else if (v && typeof v === "object" && k !== "parent") walk(v);
        }
      };
      walk(ast);
      if (!edits.length) return null;
      // Last offset first, so the earlier offsets stay where they were.
      edits.sort((x, y) => y[0] - x[0]);
      let out = code;
      for (const [at, text] of edits) out = out.slice(0, at) + text + out.slice(at);
      return { code: out, map: null };
    },
  };
}

// Wails serves the built assets from frontend/dist and injects its runtime
// bindings at window.go / window.runtime.
export default defineConfig({
  plugins: [svelte(), lazyGate(), brandMark()],
  build: {
    // Emit assets Wails embeds; keep it self-contained.
    outDir: "dist",
    emptyOutDir: true,
    rollupOptions: {
      output: {
        // Split third-party deps into their own long-cached chunk so the app
        // chunk stays lean and a code change doesn't re-download the vendor JS.
        //
        // The QR libraries are the exception. They are large, they are reachable
        // from exactly two screens (the login scanner and device linking), and
        // most sessions open neither — but naming them "vendor" would pull them
        // back out of the dynamic imports at those two call sites and straight
        // into the boot chunk, which is where they are today. Returning nothing
        // for them lets the bundler give each dynamic import its own chunk.
        manualChunks(id) {
          if (/node_modules[/\\](jsqr|qrcode|encode-utf8|dijkstrajs|pngjs)[/\\]/.test(id)) return;
          if (id.includes("node_modules")) return "vendor";
        },
      },
    },
  },
});
