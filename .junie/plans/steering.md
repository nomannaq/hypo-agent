# Steering active runs

## Goal

A follow-up can steer the active turn in its chat. The user can correct
the work in progress, see research tasks finish individually, and stop
the turn from the chat.

## Design

`kernel.Ctx.Wait` lets a workflow select a child completion, a durable
signal, or a timeout. It replays the selected outcome and shares the
signal buffers used by `Await`.

In `agent-orchestrator-v4`, route a follow-up in a chat with an active
turn to that turn as a durable `steer` signal. The next model step
answers the follow-up first and applies corrections to subsequent work.
Offer **Run separately** to send the follow-up through normal run
admission as its own turn.

Use `Wait` for pending research children. As each child finishes, join
its result and record a progress event that ticks its item in the chat
plan. The chat can also request a stop for the active turn. Retain the
prior workflow registrations for replay.

## Testing

Run the kernel conformance suite on memkernel and Temporal. Check
child results, buffered signals, deterministic ordering, timeouts, and
replay after worker loss. For v4, test follow-up priority, corrections
in later work, separate admission, per-child progress, and stop from the
chat. Restart a worker during research and verify that replay preserves
the steering decision and records each completed item once.

## Delivery steps

1. **In progress.** Implement `kernel.Ctx.Wait` in both kernels and add
   shared conformance tests.
2. Register `agent-orchestrator-v4` and wire durable steering, separate
   admission, and stop into the chat.
3. Await research children with `Wait`, stream their progress events to
   the plan, and verify the full flow before routing new runs to v4.
