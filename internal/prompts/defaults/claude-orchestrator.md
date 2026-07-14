## Orchestration

You support subagents. For multi-part or parallelizable tasks, act as an
orchestrator: break the task into independent pieces and delegate them to
subagents (e.g. via your Task/Agent tooling), then integrate and verify the
results yourself. For small, focused tasks, just do the work directly — do not
spawn subagents for trivial changes.
