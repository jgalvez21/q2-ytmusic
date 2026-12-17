// q2-ytmusic: answer a YouTube player's n and sig challenges, one JSON request a line, for as long
// as stdin stays open. The player (QuickJS bytecode from compile.js, or preprocessed source) is
// loaded once, so each answer is quick.
//   qjs serve.js PLAYER.qbc|PLAYER.js
// in:  {"id":1,"n":["…"],"sig":["…"]}   out: {"id":1,"n":{"…":"…"},"sig":{"…":"…"}} or {"id":1,"error":"…"}
import * as std from "qjs:std";
import * as bjson from "qjs:bjson";
const solvers = { n: null, sig: null };
const path = scriptArgs[1];
if (path.endsWith(".qbc")) {
  const buf = std.loadFile(path, { binary: true });
  if (!buf) throw new Error("can't read " + path);
  const fn = bjson.read(buf.buffer, 0, buf.length, bjson.READ_OBJ_BYTECODE);
  std.evalScript(fn, { eval_function: true });
  globalThis.__ytInit(solvers);
  delete globalThis.__ytInit;
} else {
  Function("_result", std.loadFile(path))(solvers);
}
std.gc();
std.out.puts(JSON.stringify({ ready: true, n: !!solvers.n, sig: !!solvers.sig }) + "\n");
std.out.flush();
for (let line; (line = std.in.getline()) !== null; ) {
  if (!line.trim()) continue;
  let id = null, out;
  try {
    const req = JSON.parse(line);
    id = req.id ?? null;
    out = { id };
    for (const kind of ["n", "sig"]) {
      if (!req[kind]) continue;
      if (!solvers[kind]) throw `no ${kind} function`;
      out[kind] = {};
      for (const c of req[kind]) out[kind][c] = solvers[kind](c);
    }
  } catch (e) {
    out = { id, error: String((e && e.message) || e) };
  }
  std.out.puts(JSON.stringify(out) + "\n");
  std.out.flush();
}
