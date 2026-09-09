# Implementation Plan: {{ID}}

> **Task ID:** {{ID}}

## PHASE 0: PRE-FLIGHT HANDSHAKE & AGENT LOCKOUT

> **CRITICAL AGENT INSTRUCTION:** You are currently locked in "READ-ONLY
> PLANNING MODE". You are strictly unauthorized to create, delete, or modify
> any project code files, configuration files, or scripts. You may only use
> file reading tools to gather context and output text planning.

### Step 1: Rule Ingestion Requirement

To unlock the execution phases, you must first read and parse AGENTS.md (and
its required initialization guardrails like ARCHITECTURE.md), as well as
docs/TASK_MANAGEMENT_GUIDE.md for task tracking workflows.

- **Action Required**: Provide the human with a brief 2-sentence summary of how
  the AGENTS.md rules govern this specific task.
- **Action Required**: Quote the exact line from the rules/architecture docs
  that dictates how this specific feature should be structured or placed.

### Step 2: Human Authorization Token

- **Current Status:** LOCKED
- **Instructions for AI**: To request modification authorization, you must
  draft your proposed approach in Phase 1 below and then output the exact
  string: [REQUESTING_WRITE_AUTHORIZATION] to the user.
- **Do not modify code until the human explicitly replies with:**
  [WRITE_AUTHORIZATION_GRANTED]. Once granted, you may update the status
  above to UNLOCKED and proceed to Phase 2.

---

## PHASE 1: Architectural Blueprint

_(To be populated by the AI during the READ-ONLY planning phase)_

### Objective

- **Current Behavior:** [What does the system do right now?]
- **Expected Behavior:**
  [What should the system do after this task is complete?]
- **Acceptance Criteria:**
  - [ ] [Criteria 1 (e.g., The API returns a 200 OK with the new JSON payload)]
  - [ ] [Criteria 2]

### Files to Modify

- **[file_path]**:
  [Brief description of what is changing in this file (e.g., adding X function, updating Y struct)]
- **[file_path]**: [Brief description of what is changing in this file]

### Proposed Implementation & Mockups

_[Provide detailed step-by-step logic of what will change. YOU MUST INCLUDE
pseudo-code, structural mockups, or diff-style representations of the
specific functions, interfaces, or components being modified. Ensure this
aligns with project rules.]_

---

## PHASE 2: Execution

_(Agent executes steps here ONLY after status is changed to UNLOCKED)_

- [ ] Run `metaboard task status {{ID}} IN-PROGRESS` to mark the start of work.
- [ ] [Execution Step 1]
- [ ] [Execution Step 2]
- [ ] [Execution Step 3]

---

## PHASE 3: Testing & Verification

_(Agent ensures changes comply with TESTING.md rules)_

- [ ] All new logic has corresponding test coverage.
- [ ] No regression introduced.
- [ ] Adheres to Git Hygiene guidelines (e.g., no transient artifacts left
      behind).

### Step 3: Human Completion Token

- **Current Status:** PENDING VERIFICATION
- **Instructions for AI**: Once execution and testing are complete, you must
  output the exact string [REQUESTING_COMPLETION_AUTHORIZATION] and wait.
- **Do not mark the task as completed until the human explicitly replies
  with:** [COMPLETION_AUTHORIZATION_GRANTED]. Once granted, update the status
  above to VERIFIED.

- [ ] Run `metaboard task status {{ID}} COMPLETED` (or link PR) as instructed
      in docs/TASK_MANAGEMENT_GUIDE.md.
