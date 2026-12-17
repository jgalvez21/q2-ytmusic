// q2-ytmusic: prepare a YouTube player for the Q2 with yt-dlp's solver (EJS), once per player version.
// It takes about 150 MB, more than the Q2 has, so q2-ytmusic-prep runs it on a computer.
//   qjs prep.js EJS.js PLAYER.js OUT.js
import * as std from "qjs:std";
import * as os from "qjs:os";
const [, ejsPath, playerPath, outPath] = scriptArgs;
std.evalScript(std.loadFile(ejsPath));
const res = globalThis.jsc.default({ type: "player", player: std.loadFile(playerPath), requests: [], output_preprocessed: true });
if (res.type !== "result" || !res.preprocessed_player) {
  std.err.puts("prep: " + JSON.stringify(res).slice(0, 500) + "\n");
  std.exit(1);
}
const f = std.open(outPath + ".tmp", "w");
f.puts(res.preprocessed_player);
f.close();
os.rename(outPath + ".tmp", outPath);
