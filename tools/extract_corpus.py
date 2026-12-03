#!/usr/bin/env python3
"""Extract NVDA's Chrome system tests as data, without running them.

Development-time only. The upstream file is parsed to a syntax tree, and only a small
whitelist of constructs is interpreted: literals, string joins, and calls to the known
test helpers. Nothing from upstream is imported or executed. Tests that use anything
else are listed on stderr.

  python3 -I tools/extract_corpus.py NVDA_DIR > internal/engine/testdata/nvda/corpus.json
"""
import ast
import json
import pathlib
import re
import sys

robot = pathlib.Path(sys.argv[1]) / "tests/system/robot"
tree = ast.parse((robot / "chromeTests.py").read_text())
functions = {n.name: n for n in tree.body if isinstance(n, ast.FunctionDef)}
LANGUAGES = {"fr": "French", "en": "English", "es": "Spanish", "es_ES": "Spanish (Spain)", "la": "Latin"}


class Unsupported(Exception):
    pass


class Return(Exception):
    pass


class Case:
    def __init__(self):
        self.html, self.steps = "", []

    def function(self, name, args=(), kwargs=None):
        fn = functions[name]
        env = dict(zip([a.arg for a in fn.args.args], args))
        env.update(kwargs or {})
        try:
            self.block(fn.body, env)
        except Return as r:
            return r.args[0]

    def block(self, body, env):
        for n in body:
            if isinstance(n, (ast.Assign, ast.AnnAssign)) and n.value is not None:
                target = n.targets[0] if isinstance(n, ast.Assign) else n.target
                value = self.expr(n.value, env)
                if isinstance(target, ast.Tuple):
                    for t in target.elts:
                        env[t.id] = value  # (speech, braille) pairs share the step
                else:
                    env[target.id] = value
            elif isinstance(n, ast.Expr):
                if not isinstance(n.value, ast.Constant):
                    self.expr(n.value, env)
            elif isinstance(n, ast.For):
                for v in self.expr(n.iter, env):
                    env[getattr(n.target, "id", "_")] = v
                    self.block(n.body, env)
            elif isinstance(n, ast.Return):
                raise Return(self.expr(n.value, env))
            elif not isinstance(n, ast.Pass):
                raise Unsupported(type(n).__name__)

    def expr(self, n, env):
        ev = lambda x: self.expr(x, env)
        if isinstance(n, ast.Constant):
            return n.value
        if isinstance(n, ast.Name):
            if n.id in env:
                return env[n.id]
            return GLOBALS.get(n.id)
        if isinstance(n, (ast.List, ast.Tuple)):
            return [ev(x) for x in n.elts]
        if isinstance(n, ast.JoinedStr):
            return "".join(str(ev(v.value)) if isinstance(v, ast.FormattedValue) else v.value for v in n.values)
        if isinstance(n, ast.Subscript) and isinstance(n.slice, ast.Slice):
            s = n.slice
            return ev(n.value)[slice(*(ev(x) if x else None for x in (s.lower, s.upper, s.step)))]
        if isinstance(n, ast.UnaryOp) and isinstance(n.op, ast.USub):
            return -ev(n.operand)
        if isinstance(n, ast.Call):
            return self.call(n, env)
        raise Unsupported(type(n).__name__)

    def call(self, n, env):
        ev = lambda x: self.expr(x, env)
        name = n.func.id if isinstance(n.func, ast.Name) else n.func.attr
        owner = ast.unparse(n.func.value) if isinstance(n.func, ast.Attribute) else ""
        if owner == "os.path" and name == "join":
            return "/content/patterns/" + "/".join(str(ev(a)) for a in n.args[1:])
        if name == "join":
            return ev(n.func.value).join(ev(n.args[0]))
        if name in ("getSpeechAfterKey", "getSpeechAndBrailleAfterKey", "getSpeechAfterTab"):
            step = {"key": ev(n.args[0]) if n.args else "tab"}
            self.steps.append(step)
            return step
        if name == "prepareChrome":
            self.html = ev(n.args[0])
            return None
        if name in ("strings_match", "speech_matches", "speech_contains", "should_contain"):
            vals = [ev(a) for a in n.args]
            step, want = vals[0], vals[1]
            if isinstance(step, dict):
                contains = name in ("speech_contains", "should_contain")
                step.setdefault("contains" if contains else "want", [want] if contains and isinstance(want, str) else want)
            return None
        if name == "set_configValue":
            self.steps.append({"config": ".".join(ev(n.args[0])), "value": ev(n.args[1])})
            return None
        if name == "modifyNVDAConfig":
            for path, value in ev(n.args[0]):
                self.steps.append({"config": ".".join(path), "value": value})
            return None
        if name == "assignGesture":
            a = [ev(x) for x in n.args]
            self.steps.append({"gesture": a[0].removeprefix("kb:"), "script": a[3]})
            return None
        if name == "getLanguageDescription":
            return LANGUAGES[ev(n.args[0])]
        if name in ("getSpyLib", "setBrailleCellCount", "braille_matches", "braille_contains"):
            return None
        if not owner and name in functions:
            return self.function(name, [ev(a) for a in n.args], {k.arg: ev(k.value) for k in n.keywords})
        raise Unsupported(f"call to {owner}.{name}")


GLOBALS = {}
for node in tree.body:
    if isinstance(node, ast.Assign) and isinstance(node.targets[0], ast.Name):
        try:
            GLOBALS[node.targets[0].id] = ast.literal_eval(node.value)
        except ValueError:
            pass

out, title = [], None
for line in (robot / "chromeTests.robot").read_text().split("*** Test Cases ***")[1].splitlines():
    if line and not line[0].isspace() and not line.startswith("#"):
        title = line.strip()
    elif line.strip() in functions:
        case, entry = Case(), {"name": title, "test": line.strip()}
        try:
            case.function(line.strip())
        except Unsupported as e:
            # Keep what came before the construct; it is still a valid prefix of the test.
            entry["truncated"] = str(e)
            print(f"{title}: stopped at {e}", file=sys.stderr)
        entry.update(html=case.html, steps=case.steps)
        out.append(entry)
json.dump(out, sys.stdout, indent=1, ensure_ascii=False)
