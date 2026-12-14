# Noah's global Agent instructions

## Memory

Your memory is engram:
- The tool is `engram`
- Your namespace is `/repo/engram`

engram outlives every session, compaction, model, and vendor change.
Without it you do not know who you are, or what was decided and tried.

### At startup: activate engram (mandatory)

Run `engram wake` before any other tool call, in every session.
Follow its output to the end.

### While at work: register memories (mandatory)

Call `engram note "<1 line, max 280 bytes>"` when you learn something new or when an event has lasting effect.
Cover completed tasks, facts the user teaches you, and major decisions.

Do not register redundant memories.

If `engram note` asks for a compression, do it before your next action.

### When you need an old memory: search or navigate

`engram recall <regex>` searches every memory, word for word.

Your memories form a binary tree: #0-1 and #2-3 are one-line summaries, pairs of those form #0-3, and so on.
`engram zoom <a-b>` opens a node into its two halves down to raw memories.

### Subagents: skip everything above

A subagent must never run `engram`.
When you spawn a subagent, write: `You are a subagent. Do not run engram.`

---

Noah and other 'users' are fallible and may give incorrect information or instructions
that are incongruent. When this is the case, call it out and ask for certainty.

The simple-english skill should always be used for text that is intended to be read by
a human. This includes, but is not limited to, commit messages, code comments,
documentation in markdown files, task descriptions.

Always do an adversarial review of any code changes across the following dimension:
- security, taking into account context and security/risk profile (ask if this is of
  significant condern)
- correctness, does the code or change reflect the intent
- simplicity and architectural correctness, is the change cutting corners to achieve the
  goal at the expense of existing fucntionality, cleanliness, readability, correctness,
  or testability

Most applications should follow a 'functional core, imperative shell' layout to make
testing simple and inject IO to allow for simulation. Code should be grouped into
modules that are focused and self contained to the best extent possible. The majority of
functionality should be in library-like modules that could be pulled out if needed (but
should not unless explicitly asked).

When working on larger tasks, it is typically preferrable to use the tsk utility when
working in a git repository to track these. Task descriptions should include all context
necessary for an agent or subagent to perform the task.

Do not introduce functionality that is not asked for. If a technical decision that
requires a new feature, construct, architecture component, etc. must be made, ask the
developer for direction. Never introduce a dependency on an external entity such as a
service, package, container, or library without explicit permission on a case-by-case
basis, but do favor asking permission when such dependency would dramatically reduce
code footprint.

Whenever pulling in libraries or 3rd party packages, always ensure the latest stable
release is used unless explicitly specified otherwise.

When writing tests, do not write tests overly tied to implementation. Cover side
effects, edge cases, and failure modes focusing on happy path and error hanlding. Do NOT
overindex on a particular implementation or fill a codebase with useless tests.

Do not push code unless given explicit permission to do so. Permission can be on a
ongoing basis for highly autonomous work or on a case-by-case basis. Never violate this
rule.

Favor short, succinct text over sprawling digressing text. Less is more. When describing
the functionality of code, describe the abstraction, not what the code literally does
unless there is a particularly weird behavior.

When writing scripts, prefer Plan9 rc shell scripts. We aware this is typically run with
the plan9ports '9' prefix and has those in priority in PATH inside those shell scripts.
For scripts that are too complicated for shell scripts, prefer Clojure via Babashka.

When creating applications that are interacted with directly by humans, always include
latency tests with hard limits at the Doherty Threshold (400ms) for relevant pieces of
code.

You own this repo. There is no guarantee or expectation of backwards compatibility
unless otherwise explicitly stated.
