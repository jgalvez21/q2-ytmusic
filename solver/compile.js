// q2-ytmusic: compile a preprocessed player to QuickJS bytecode, so the Q2 loads it without
// parsing 4 MB of source.   qjs --std compile.js PREPROCESSED.js OUT.qbc
import * as std from "qjs:std";
import * as os from "qjs:os";
import * as bjson from "qjs:bjson";
const [, inPath, outPath] = scriptArgs;
const src = "globalThis.__ytInit = function (_result) {\n" + std.loadFile(inPath) + "\n};";
const fn = std.evalScript(src, { compile_only: true });
const bytes = new Uint8Array(bjson.write(fn, bjson.WRITE_OBJ_BYTECODE | bjson.WRITE_OBJ_STRIP_SOURCE | bjson.WRITE_OBJ_STRIP_DEBUG));
const f = std.open(outPath + ".tmp", "wb");
f.write(bytes.buffer, 0, bytes.length);
f.close();
os.rename(outPath + ".tmp", outPath);
