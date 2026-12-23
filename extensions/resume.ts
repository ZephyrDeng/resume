// 会话开始和每轮结束时，把所在工作树的分支与提交记给 resume，供工作树删掉后重建
import { spawn } from "node:child_process";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

export default function (pi: ExtensionAPI) {
  const note = (_event: unknown, ctx: any) => {
    if (!ctx.sessionManager.getSessionFile()) return; // --no-session
    const child = spawn("resume", ["--hook"], { detached: true, stdio: ["pipe", "ignore", "ignore"] });
    child.on("error", () => {});
    child.stdin.on("error", () => {});
    child.stdin.end(JSON.stringify({ session_id: ctx.sessionManager.getSessionId(), cwd: ctx.cwd }));
    child.unref();
  };
  pi.on("session_start", note);
  pi.on("agent_settled", note);
}
