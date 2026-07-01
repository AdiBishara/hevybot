import sys
import json
import re


COMPLEX = (
    "ROUTING [OPUS — handle directly]: This is complex codebase work. "
    "Do NOT delegate. Use your full capability."
)

MODERATE = (
    "ROUTING [SONNET — delegate]: This is a moderate code task. "
    'Spawn Agent(model="claude-sonnet-4-6") with the full task + relevant context. '
    "Relay its response verbatim."
)

SIMPLE = (
    "ROUTING [HAIKU — delegate]: This is a simple question or explanation. "
    'Spawn Agent(model="claude-haiku-4-5-20251001") with the question + any needed context. '
    "Relay its response verbatim."
)


def classify(prompt: str) -> str:
    p = prompt.lower().strip()

    complex_patterns = [
        r"\b(implement|build|create|architect|redesign|rewrite|restructure)\b",
        r"\b(refactor)\b.{0,40}\b(entire|whole|all|major|large|significant)\b",
        r"\b(major|large|significant|entire|whole|complete)\b.{0,40}\b(feature|change|refactor|update|rework)\b",
        r"\b(debug|diagnose|investigate)\b.{0,40}\b(complex|hard|tricky|weird|broken|failing)\b",
        r"\b(design|plan|architect)\b.{0,40}\b(system|service|pipeline|schema|flow)\b",
        r"\b(wire up|end.?to.?end|integration|orchestrat)\b",
    ]

    moderate_patterns = [
        r"\b(fix|update|modify|change|add|remove|delete|edit|rename)\b",
        r"\b(test|tests|review|check|find|look at|read|search|grep|trace|inspect)\b",
        r"\b(file|function|func|method|class|struct|module|package|handler|client|service|endpoint)\b",
        r"\.(go|py|js|ts|json|yaml|yml|sql|sh)\b",
        r"\b(bug|error|panic|crash|fail|broken|issue|problem)\b",
        r"\b(commit|diff|pr|pull request|branch|git)\b",
    ]

    simple_patterns = [
        r"^(what|how|why|when|where|who|which|explain|tell me|can you|could you|do you|is it|are there)",
        r"\b(explain|describe|summarize|definition|meaning|concept|difference between|compare)\b",
        r"\b(what is|what are|how does|why does|when should|how do i)\b",
    ]

    for pat in complex_patterns:
        if re.search(pat, p):
            return "complex"

    for pat in moderate_patterns:
        if re.search(pat, p):
            return "moderate"

    for pat in simple_patterns:
        if re.search(pat, p):
            return "simple"

    # Unknown — default to moderate (safer than haiku for a dev bot)
    return "moderate"


def main():
    try:
        data = json.load(sys.stdin)
        prompt = data.get("prompt", "")
        tier = classify(prompt)
        hint = {"complex": COMPLEX, "moderate": MODERATE, "simple": SIMPLE}[tier]
        print(json.dumps({"additionalContext": hint}))
    except Exception:
        print(json.dumps({}))


if __name__ == "__main__":
    main()
