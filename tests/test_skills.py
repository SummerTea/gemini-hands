from __future__ import annotations

import json
import os
import tempfile
import unittest
from pathlib import Path

from gemini_hands.config import parse_config, resolve_endpoint
from gemini_hands.runtime import Runtime
from gemini_hands.server import build_server, build_stdio_server
from gemini_hands.skills import (
    INSTRUCTION_BUDGET,
    MAX_CONTEXT_JSON_BYTES,
    MAX_CONVENTION_CONTENT_BYTES,
    CapabilityIndex,
    Convention,
    ConventionContext,
    Skill,
    WorkspaceContext,
    render_instructions,
)
from gemini_hands.tools import INSTRUCTIONS, guide_text


class SkillIndexTests(unittest.TestCase):
    def test_absent_files_keep_only_the_workspace_root(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            runtime = Runtime(1000, root)
            text = render_instructions(INSTRUCTIONS, root, runtime.capability_index())
            self.assertTrue(text.startswith(INSTRUCTIONS))
            self.assertTrue(text.endswith(f"Workspace root: {root}\n"))
            self.assertEqual(text.count("Workspace root:"), 1)
            self.assertNotIn("project convention", text)
            self.assertNotIn("Skills:", text)
            payload = json.loads(runtime.capability_index().to_json())
            self.assertEqual(payload["workspace"], str(root))
            self.assertEqual(payload["conventions"], [])
            self.assertEqual(payload["skills"], [])
            self.assertEqual(payload["omitted"], 0)

    def test_conventions_and_skills_are_indexed_without_bodies(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            (root / "AGENTS.md").write_text("# agents\nSECRET_AGENTS_BODY\n", encoding="utf-8")
            (root / "CLAUDE.md").write_text("# claude\nSECRET_CLAUDE_BODY\n", encoding="utf-8")
            _write_skill(root, "demo", "---\nname: demo\ndescription: Demo skill\n---\nSECRET_SKILL_BODY\n")
            runtime = Runtime(1000, root)
            text = render_instructions(INSTRUCTIONS, root, runtime.capability_index())
            agents = f"AGENTS.md: {root / 'AGENTS.md'} — project convention; read this file before acting."
            claude = f"CLAUDE.md: {root / 'CLAUDE.md'} — project convention; read this file before acting."
            self.assertIn(f"Workspace root: {root}", text)
            self.assertIn(agents, text)
            self.assertIn(claude, text)
            self.assertLess(text.index("Workspace root:"), text.index(agents))
            self.assertLess(text.index(agents), text.index(claude))
            self.assertLess(text.index(claude), text.index("demo — Demo skill —"))
            self.assertIn(str(root / ".agents" / "skills" / "demo" / "SKILL.md"), text)
            self.assertNotIn("SECRET_AGENTS_BODY", text)
            self.assertNotIn("SECRET_CLAUDE_BODY", text)
            self.assertNotIn("SECRET_SKILL_BODY", text)
            self.assertEqual(text.count("Workspace root:"), 1)
            payload = json.loads(runtime.capability_index().to_json())
            self.assertEqual([item["name"] for item in payload["conventions"]], ["AGENTS.md", "CLAUDE.md"])
            self.assertEqual(payload["skills"][0]["name"], "demo")
            self.assertEqual(payload["skills"][0]["description"], "Demo skill")

    def test_only_agents_skills_is_scanned(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            _write_skill(root, "visible", "---\nname: visible\ndescription: shown\n---\nVISIBLE_BODY\n")
            _write_skill(root, "hidden", "---\nname: claude-skill\ndescription: hidden\n---\n", ".claude/skills")
            _write_skill(root, "hidden", "---\nname: opencode-skill\ndescription: hidden\n---\n", ".opencode/skills")
            _write_skill(root, "hidden", "---\nname: root-skill\ndescription: hidden\n---\n", "skills")
            nested = root / ".agents" / "skills" / "visible" / "nested"
            nested.mkdir()
            (nested / "SKILL.md").write_text("---\nname: nested-skill\ndescription: hidden\n---\n", encoding="utf-8")
            (root / ".agents" / "skills" / "SKILL.md").write_text("---\nname: too-high\ndescription: hidden\n---\n", encoding="utf-8")
            notes = root / ".agents" / "skills" / "notes"
            notes.mkdir()
            (notes / "README.md").write_text("---\nname: notes\ndescription: hidden\n---\n", encoding="utf-8")
            text, payload = _index(root)
            self.assertIn("visible — shown —", text)
            for hidden in ("claude-skill", "opencode-skill", "root-skill", "nested-skill", "too-high", "notes"):
                self.assertNotIn(hidden, text)
                self.assertNotIn(hidden, json.dumps(payload))
            self.assertEqual([item["name"] for item in payload["skills"]], ["visible"])

    def test_frontmatter_is_sanitized_and_equal_names_keep_directory_order(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            dirty = (
                "---\n"
                'name: "bad\x00name\x1b[2m"\n'
                "description: >\n"
                "  hello\n"
                "  world — injected\n"
                "---\n"
                "BODY_MARKER_9f3a\n"
            )
            _write_skill(root, "dirty", dirty)
            _write_skill(root, "long", f"---\nname: {'n' * 80}\ndescription: {'d' * 200}\n---\nLONG_BODY\n")
            _write_skill(root, "plain", "plain skill\nPLAIN_BODY\n")
            _write_skill(root, "b-dir", "---\nname: same\ndescription: second\n---\n")
            _write_skill(root, "a-dir", "---\nname: same\ndescription: first\n---\n")
            text, payload = _index(root)
            by_dir = {Path(item["path"]).parent.name: item for item in payload["skills"]}
            self.assertEqual(by_dir["dirty"]["name"], "badname")
            self.assertEqual(by_dir["dirty"]["description"], "hello world - injected")
            self.assertEqual(by_dir["long"]["name"], ("n" * 63) + "…")
            self.assertEqual(by_dir["long"]["description"], ("d" * 159) + "…")
            self.assertEqual(by_dir["plain"]["name"], "plain")
            self.assertEqual(by_dir["plain"]["description"], "(no description)")
            same = [item for item in payload["skills"] if item["description"] in {"first", "second"}]
            self.assertEqual([Path(item["path"]).parent.name for item in same], ["a-dir", "b-dir"])
            for marker in ("BODY_MARKER_9f3a", "LONG_BODY", "PLAIN_BODY", "\x00", "\x1b"):
                self.assertNotIn(marker, text)
                self.assertNotIn(marker, json.dumps(payload))
            self.assertNotIn("\n", by_dir["dirty"]["description"])

    def test_symlink_escapes_and_sensitive_paths_are_skipped(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            parent = Path(workspace).resolve()
            root = parent / "ws"
            root.mkdir()
            outside = parent / "outside"
            outside.mkdir()
            (outside / "SKILL.md").write_text("---\nname: leaked\ndescription: no\n---\nLEAKED_BODY\n", encoding="utf-8")
            skills = root / ".agents" / "skills"
            skills.mkdir(parents=True)
            os.symlink(outside, skills / "evil")
            link_file = skills / "linked-file"
            link_file.mkdir()
            os.symlink(outside / "SKILL.md", link_file / "SKILL.md")
            _write_skill(root, "good", "---\nname: good\ndescription: ok\n---\n")
            secret = skills / "creds"
            secret.mkdir()
            (secret / "SKILL.md").write_text("---\nname: creds\ndescription: token\n---\nTOKEN_BODY\n", encoding="utf-8")
            previous = os.environ.get("GEMINI_HANDS_HOME")
            os.environ["GEMINI_HANDS_HOME"] = str(secret)
            self.addCleanup(_restore_env, "GEMINI_HANDS_HOME", previous)
            text, payload = _index(root)
            blob = json.dumps(payload)
            self.assertIn("good — ok —", text)
            for hidden in ("leaked", "creds", "LEAKED_BODY", "TOKEN_BODY"):
                self.assertNotIn(hidden, text)
                self.assertNotIn(hidden, blob)
            self.assertEqual([item["name"] for item in payload["skills"]], ["good"])

            escaped = parent / "escaped"
            escaped.mkdir()
            outside_root = parent / "outside-skills"
            (outside_root / "evil").mkdir(parents=True)
            (outside_root / "evil" / "SKILL.md").write_text(
                "---\nname: leaked-root\ndescription: no\n---\nLEAKED_ROOT\n",
                encoding="utf-8",
            )
            (escaped / ".agents").mkdir()
            os.symlink(outside_root, escaped / ".agents" / "skills")
            escaped_text, escaped_payload = _index(escaped)
            self.assertNotIn("leaked-root", escaped_text)
            self.assertNotIn("Skills:", escaped_text)
            self.assertEqual(escaped_payload["skills"], [])
            self.assertIn(f"Workspace root: {escaped}", escaped_text)

    def test_budget_overflow_keeps_the_prefix_and_list_skills_returns_every_indexed_skill(self) -> None:
        empty = CapabilityIndex(
            workspace="/work",
            conventions=(Convention("AGENTS.md", "/work/AGENTS.md"),),
            skills=(),
            omitted=0,
            stamp=(),
        )
        prefix = render_instructions("GUIDE\n", "/work", empty, budget=10**9)
        skills = tuple(
            Skill(f"s{i}", "d" * 40, f"/work/s{i}.md")
            for i in range(5)
        )
        index = CapabilityIndex("/work", empty.conventions, skills, 0, ())
        wide = render_instructions("GUIDE\n", "/work", index, budget=10**9)
        self.assertNotIn("more skills", wide)
        self.assertLess(wide.index("Workspace root:"), wide.index("AGENTS.md:"))
        self.assertLess(wide.index("AGENTS.md:"), wide.index("s0 —"))
        header = "\nSkills:\n"
        note = "… and 5 more skills, call list_skills\n"
        tight = render_instructions("GUIDE\n", "/work", index, budget=len((prefix + header + note).encode()))
        self.assertIn("Workspace root: /work", tight)
        self.assertIn("AGENTS.md: /work/AGENTS.md — project convention; read this file before acting.", tight)
        self.assertIn(note.strip(), tight)
        self.assertNotIn("s0 —", tight)
        self.assertLessEqual(len(tight.encode()), len((prefix + header + note).encode()))
        first = f"s0 — {'d' * 40} — /work/s0.md\n"
        one_note = "… and 4 more skills, call list_skills\n"
        one = render_instructions(
            "GUIDE\n",
            "/work",
            index,
            budget=len((prefix + header + first + one_note).encode()),
        )
        self.assertIn("s0 —", one)
        self.assertNotIn("s1 —", one)
        self.assertIn(one_note.strip(), one)

        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            (root / "AGENTS.md").write_text("agents\n", encoding="utf-8")
            for number in range(40):
                _write_skill(
                    root,
                    f"skill-{number:03d}",
                    f"---\nname: skill-{number:03d}\ndescription: {'d' * 160}\n---\nBODY\n",
                )
            text, payload = _index(root)
            self.assertLessEqual(len(text.encode()), INSTRUCTION_BUDGET)
            self.assertIn(f"Workspace root: {root}", text)
            self.assertIn("AGENTS.md:", text)
            self.assertIn("skill-000 —", text)
            self.assertNotIn("skill-039 —", text)
            self.assertRegex(text, r"… and \d+ more skills, call list_skills")
            self.assertLess(text.index("Workspace root:"), text.index("AGENTS.md:"))
            self.assertLess(text.index("AGENTS.md:"), text.index("Skills:"))
            self.assertEqual(len(payload["skills"]), 40)
            self.assertEqual(payload["skills"][0]["name"], "skill-000")
            self.assertEqual(payload["skills"][-1]["name"], "skill-039")
            self.assertEqual(payload["omitted"], 0)
            self.assertNotIn("BODY", text)

    def test_index_cap_is_200_and_list_skills_reports_the_omitted_tail(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            for number in range(205):
                _write_skill(root, f"skill-{number:03d}", f"---\nname: skill-{number:03d}\ndescription: x\n---\n")
            text, payload = _index(root)
            self.assertLessEqual(len(text.encode()), INSTRUCTION_BUDGET)
            self.assertEqual(len(payload["skills"]), 200)
            self.assertEqual(payload["omitted"], 5)
            self.assertEqual(payload["skills"][0]["name"], "skill-000")
            self.assertEqual(payload["skills"][-1]["name"], "skill-199")
            self.assertNotIn("skill-200", json.dumps(payload))
            self.assertNotIn("skill-204", text)
            self.assertIn(f"Workspace root: {root}", text)

    def test_cache_is_reused_until_a_skill_file_changes(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            path = _write_skill(root, "demo", "---\nname: demo\ndescription: Demo skill\n---\n")
            server, runtime = build_stdio_server(1000, str(root))
            first = runtime.capability_index()
            self.assertIs(runtime.capability_index(), first)
            self.assertIn("Demo skill", server.instructions or "")
            path.write_text("---\nname: demo\ndescription: Changed skill\n---\n", encoding="utf-8")
            info = path.stat()
            os.utime(path, ns=(info.st_atime_ns, info.st_mtime_ns + 1_000_000_000))
            second = runtime.capability_index()
            self.assertIsNot(second, first)
            self.assertEqual(second.skills[0].description, "Changed skill")
            self.assertIn("Changed skill", server.instructions or "")
            self.assertNotIn("Demo skill", server.instructions or "")

    def test_http_and_stdio_share_the_index_and_list_skills(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            (root / "CLAUDE.md").write_text("claude only\nCLAUDE_BODY\n", encoding="utf-8")
            _write_skill(root, "demo", "---\nname: demo\ndescription: Demo skill\n---\nSKILL_BODY\n")
            config = parse_config({"connect": "local", "listenPort": 7676, "workspace": str(root)})
            http, http_runtime = build_server(config, resolve_endpoint(config))
            stdio, stdio_runtime = build_stdio_server(1000, str(root))
            self.assertEqual(http.instructions, stdio.instructions)
            text = http.instructions or ""
            self.assertTrue(text.startswith(guide_text(http_runtime.sandbox_mode())))
            self.assertIn(f"Workspace root: {root}", text)
            self.assertIn("CLAUDE.md:", text)
            self.assertNotIn("AGENTS.md:", text)
            self.assertIn("demo — Demo skill —", text)
            self.assertNotIn("SKILL_BODY", text)
            self.assertNotIn("CLAUDE_BODY", text)
            for server, runtime in ((http, http_runtime), (stdio, stdio_runtime)):
                names = {tool.name for tool in server._tool_manager.list_tools()}
                self.assertIn("list_skills", names)
                self.assertIn("workspace_context", names)
                payload = json.loads(_tool_text(server, "list_skills"))
                self.assertEqual(payload, json.loads(runtime.capability_index().to_json()))
                self.assertEqual(payload["skills"][0]["description"], "Demo skill")
                ctx_payload = json.loads(_tool_text(server, "workspace_context"))
                self.assertEqual(ctx_payload["conventions"][0]["content"], "claude only\nCLAUDE_BODY\n")
                self.assertIs(ctx_payload["conventions"][0]["truncated"], False)
                self.assertNotIn("SKILL_BODY", json.dumps(ctx_payload))

    def test_workspace_context_empty_live_reload_and_safety(self) -> None:
        with tempfile.TemporaryDirectory() as parent_dir:
            parent = Path(parent_dir).resolve()
            empty_ws = parent / "empty"
            empty_ws.mkdir()
            empty_ctx = json.loads(Runtime(1000, empty_ws).workspace_context().to_json())
            self.assertEqual(
                empty_ctx,
                {"workspace": str(empty_ws), "conventions": [], "skills": [], "omitted": 0},
            )

            ws = parent / "ws"
            ws.mkdir()
            agents = ws / "AGENTS.md"
            claude = ws / "CLAUDE.md"
            agents.write_text("rules v1\n", encoding="utf-8")
            claude.write_text("claude v1\n", encoding="utf-8")
            skill_path = _write_skill(ws, "demo", "---\nname: demo\ndescription: Skill v1\n---\nSKILL_SECRET\n")
            config = parse_config({"connect": "local", "listenPort": 7676, "workspace": str(ws)})
            http, _ = build_server(config, resolve_endpoint(config))
            stdio, _ = build_stdio_server(1000, str(ws))

            for server in (http, stdio):
                payload = json.loads(_tool_text(server, "workspace_context"))
                self.assertEqual([c["name"] for c in payload["conventions"]], ["AGENTS.md", "CLAUDE.md"])
                self.assertEqual(payload["conventions"][0]["content"], "rules v1\n")
                self.assertEqual(payload["conventions"][1]["content"], "claude v1\n")
                self.assertEqual(payload["skills"][0]["description"], "Skill v1")
                self.assertNotIn("SKILL_SECRET", json.dumps(payload))
                self.assertNotIn("rules v1", _tool_text(server, "list_skills"))
                self.assertNotIn("rules v1", server.instructions or "")

            # Edit AGENTS.md and SKILL.md without restarting servers (even same-size AGENTS.md).
            agents.write_text("rules v2\n", encoding="utf-8")
            _bump_mtime(agents)
            skill_path.write_text("---\nname: demo\ndescription: Skill v2\n---\nSKILL_SECRET_2\n", encoding="utf-8")
            _bump_mtime(skill_path)

            for server in (http, stdio):
                payload = json.loads(_tool_text(server, "workspace_context"))
                self.assertEqual(payload["conventions"][0]["content"], "rules v2\n")
                self.assertEqual(payload["skills"][0]["description"], "Skill v2")
                self.assertNotIn("SKILL_SECRET_2", json.dumps(payload))

            # Escaped symlink and sensitive AGENTS.md are skipped cleanly.
            outside = parent / "outside.md"
            outside.write_text("OUTSIDE_SECRET\n", encoding="utf-8")
            agents.unlink()
            os.symlink(outside, agents)
            claude.unlink()
            os.symlink(ws / "CLAUDE.md.missing", claude)
            escaped_payload = json.loads(_tool_text(http, "workspace_context"))
            self.assertEqual(escaped_payload["conventions"], [])
            self.assertNotIn("OUTSIDE_SECRET", json.dumps(escaped_payload))

            agents.unlink()
            agents.write_text("SENSITIVE_SECRET\n", encoding="utf-8")
            previous = os.environ.get("GEMINI_HANDS_HOME")
            os.environ["GEMINI_HANDS_HOME"] = str(agents)
            self.addCleanup(_restore_env, "GEMINI_HANDS_HOME", previous)
            sensitive_payload = json.loads(_tool_text(http, "workspace_context"))
            self.assertEqual(sensitive_payload["conventions"], [])
            self.assertNotIn("SENSITIVE_SECRET", json.dumps(sensitive_payload))

    def test_workspace_context_truncation_binary_and_json_budget(self) -> None:
        with tempfile.TemporaryDirectory() as workspace:
            root = Path(workspace).resolve()
            # 16 KiB per-file truncation without splitting multi-byte UTF-8.
            for unit in ("中", "🚀"):
                body = "a" + (unit * (MAX_CONVENTION_CONTENT_BYTES // len(unit.encode("utf-8")) + 10))
                (root / "AGENTS.md").write_text(body, encoding="utf-8")
                _bump_mtime(root / "AGENTS.md")
                payload = json.loads(Runtime(1000, root).workspace_context().to_json())
                conv = payload["conventions"][0]
                self.assertIs(conv["truncated"], True)
                self.assertLessEqual(len(conv["content"].encode("utf-8")), MAX_CONVENTION_CONTENT_BYTES)
                self.assertNotIn("\ufffd", conv["content"])

            # Binary convention file is not inlined.
            (root / "AGENTS.md").write_bytes(b"ELF\x00binary-bytes")
            _bump_mtime(root / "AGENTS.md")
            bin_payload = json.loads(Runtime(1000, root).workspace_context().to_json())
            self.assertEqual(bin_payload["conventions"][0]["content"], "Binary file. It was not inlined.")
            self.assertIs(bin_payload["conventions"][0]["truncated"], True)

        # 56 KiB total budget trims skills into omitted first, then trims convention contents under tight cap.
        conventions = (
            ConventionContext("AGENTS.md", "/work/AGENTS.md", "中" * 4000, False),
            ConventionContext("CLAUDE.md", "/work/CLAUDE.md", "🚀" * 2000, False),
        )
        skills = tuple(
            Skill(f"s{i:04d}", "d" * 120, "/work/" + ("p" * 2000) + f"/{i}")
            for i in range(40)
        )
        wide = WorkspaceContext("/work", conventions, skills, 0)
        wide_raw = wide.to_json()
        self.assertLessEqual(len(wide_raw.encode("utf-8")), MAX_CONTEXT_JSON_BYTES)
        wide_payload = json.loads(wide_raw)
        self.assertGreater(wide_payload["omitted"], 0)
        self.assertLess(len(wide_payload["skills"]), 40)
        self.assertIs(wide_payload["conventions"][0]["truncated"], False)

        tight_raw = wide.json_within(400)
        self.assertLessEqual(len(tight_raw.encode("utf-8")), 400)
        tight_payload = json.loads(tight_raw)
        self.assertEqual(tight_payload["skills"], [])
        self.assertEqual(tight_payload["omitted"], 40)
        self.assertTrue(all(item["truncated"] for item in tight_payload["conventions"]))
        for item in tight_payload["conventions"]:
            self.assertNotIn("\ufffd", item["content"])

    def test_http_initialize_refreshes_instructions_across_sessions(self) -> None:
        import asyncio
        import socket
        import threading

        import uvicorn
        from mcp import ClientSession
        from mcp.client.streamable_http import streamable_http_client

        from gemini_hands.server import http_app

        with tempfile.TemporaryDirectory() as home, tempfile.TemporaryDirectory() as workspace:
            os.environ["GEMINI_HANDS_HOME"] = home
            self.addCleanup(_restore_env, "GEMINI_HANDS_HOME", None)
            root = Path(workspace).resolve()
            agents = root / "AGENTS.md"
            agents.write_text("initial agents\n", encoding="utf-8")
            skill = _write_skill(root, "live", "---\nname: live\ndescription: Initial live desc\n---\n")

            with socket.socket() as sock:
                sock.bind(("127.0.0.1", 0))
                port = int(sock.getsockname()[1])
            cfg = parse_config({"connect": "local", "listenPort": port, "holdMs": 2000, "workspace": str(root)})
            app, _ep, _rt = http_app(cfg)
            uv_srv = uvicorn.Server(uvicorn.Config(app, host="127.0.0.1", port=port, log_level="error"))
            uv_srv.install_signal_handlers = lambda: None  # type: ignore[method-assign]
            thread = threading.Thread(target=uv_srv.run, daemon=True)
            thread.start()
            self.addCleanup(lambda: setattr(uv_srv, "should_exit", True))
            for _ in range(50):
                try:
                    with socket.create_connection(("127.0.0.1", port), 0.2):
                        break
                except OSError:
                    import time
                    time.sleep(0.1)

            async def run_sessions() -> None:
                url = f"http://127.0.0.1:{port}/mcp"
                async with streamable_http_client(url) as (read, write):
                    async with ClientSession(read, write) as sess1:
                        init1 = await sess1.initialize()
                        self.assertIn("Initial live desc", init1.instructions or "")
                        self.assertIn("workspace_context", init1.instructions or "")
                        ctx1 = json.loads(_extract_text(await sess1.call_tool("workspace_context", {})))
                        self.assertEqual(ctx1["conventions"][0]["content"], "initial agents\n")

                        agents.write_text("updated agents\n", encoding="utf-8")
                        _bump_mtime(agents)
                        skill.write_text("---\nname: live\ndescription: Updated live desc\n---\n", encoding="utf-8")
                        _bump_mtime(skill)

                        ctx_after = json.loads(_extract_text(await sess1.call_tool("workspace_context", {})))
                        self.assertEqual(ctx_after["conventions"][0]["content"], "updated agents\n")
                        self.assertEqual(ctx_after["skills"][0]["description"], "Updated live desc")

                async with streamable_http_client(url) as (read, write):
                    async with ClientSession(read, write) as sess2:
                        init2 = await sess2.initialize()
                        self.assertIn("Updated live desc", init2.instructions or "")
                        self.assertNotIn("Initial live desc", init2.instructions or "")

            asyncio.run(run_sessions())


def _write_skill(root: Path, directory: str, body: str, tree: str = ".agents/skills") -> Path:
    skill = root / tree / directory
    skill.mkdir(parents=True, exist_ok=True)
    path = skill / "SKILL.md"
    path.write_text(body, encoding="utf-8")
    return path


def _index(root: Path) -> tuple[str, dict]:
    runtime = Runtime(1000, root)
    index = runtime.capability_index()
    return render_instructions(INSTRUCTIONS, root, index), json.loads(index.to_json())


def _tool_text(server, name: str) -> str:
    import asyncio

    result = asyncio.run(server.call_tool(name, {}))
    return "".join(block.text for block in result.content if getattr(block, "type", "") == "text")


def _extract_text(result: object) -> str:
    return "".join(block.text for block in result.content if getattr(block, "type", "") == "text")  # type: ignore[attr-defined]


def _bump_mtime(path: Path) -> None:
    info = path.stat()
    os.utime(path, ns=(info.st_atime_ns, info.st_mtime_ns + 2_000_000_000))


def _restore_env(name: str, previous: str | None) -> None:
    if previous is None:
        os.environ.pop(name, None)
    else:
        os.environ[name] = previous


if __name__ == "__main__":
    unittest.main()
