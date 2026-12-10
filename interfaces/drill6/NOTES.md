# The State pattern in Go: a mental model for beginners

A note to keep. Every example here uses a **door** (open, closed, locked),
not a vending machine, so the drill is still yours to solve. The *shape* is
the same.

---

## 1. The problem: same button, different behaviour

A door has three buttons: `Open()`, `Close()`, `Lock()`. What each button
does **depends on the door's current situation**:

|            | Open()            | Close()          | Lock()            |
|------------|-------------------|------------------|-------------------|
| **closed** | → open            | "already closed" | → locked          |
| **open**   | "already open"    | → closed         | "close it first"  |
| **locked** | "it's locked"     | "already closed" | "already locked"  |

### The beginner way: an `if`/`switch` in every method

```go
func (d *Door) Open() error {
	switch d.status {
	case "closed":
		d.status = "open"
		return nil
	case "open":
		return ErrAlreadyOpen
	case "locked":
		return ErrLocked
	}
	return nil
}
// ...and the SAME 3-case switch again in Close(), and again in Lock()
```

It works for 3 states and 3 buttons. But with **5 states and 5 buttons**,
that's 25 cases **scattered across 5 methods**. To add a state, you hunt
through **every** method and add a case. Forget one, and that button
silently does nothing.

---

## 2. The idea in one sentence

> **Put each state's behaviour in its own type. The door just remembers
> which state it's in and passes every button press to that state.**

### Analogy: the rule card

A receptionist has a stack of **rule cards**, one per situation ("door
closed", "door open", "door locked"). Only **one** card is on the desk at a
time.

- When you press a button, the receptionist **doesn't think**. They read
  the card on the desk and do what it says.
- Some instructions say "now swap the card for the 'open' card". **That's a
  state change.**

The receptionist is the **door** (the *context*). The cards are the
**states**. The receptionist never has a big `switch`; the cards hold the
rules.

---

## 3. The three parts in Go

```
             ┌──────────────────────────────────────────┐
 caller ───▶ │ Door (context)                           │
  Open()     │   mu     sync.Mutex                      │
             │   state  doorState  ◀── current card     │
             │   data   (anything all states share)     │
             └───────────────┬──────────────────────────┘
                             │ d.state.open(d)  ("read the card")
              ┌──────────────┼──────────────┐
              ▼              ▼              ▼
         closedState     openState     lockedState      ← one struct per state
         (struct{})      (struct{})    (struct{})         each has ALL the methods
```

### Part 1: the state **interface**, with one method per button

```go
type doorState interface {
	open(d *Door) error
	close(d *Door) error
	lock(d *Door) error
	name() string
}
```

- **One method per action** the outside world can trigger.
- Each method receives **`d *Door`**, so the state can read or change the
  door's data and **swap the card** (`d.state = ...`).
- **Lowercase** (`doorState`, `open`) means unexported. Callers never see
  states; they only see `Door`'s methods. It's an **internal detail**.

### Part 2: one **struct per state**, each implementing every method

```go
type closedState struct{}   // empty struct: no fields, no memory, zero bytes

func (closedState) open(d *Door) error {
	d.state = openState{}    // ← STATE CHANGE: swap the card
	return nil
}
func (closedState) close(d *Door) error { return ErrAlreadyClosed }
func (closedState) lock(d *Door) error  { d.state = lockedState{}; return nil }
func (closedState) name() string        { return "closed" }
```

Go syntax notes:
- `struct{}` is a struct with **no fields**. It's used when a type needs
  **methods but no data**.
- `func (closedState) open(...)` is a receiver with **no name**. We don't
  use it, so we don't name it. It's a **value receiver**, so both
  `closedState{}` and `&closedState{}` satisfy the interface (REVISION 2).
- `closedState{}` creates a value of it. It's free, since it has zero bytes.

### Part 3: the **context** (Door), which holds data and the current state

```go
type Door struct {
	mu    sync.Mutex
	state doorState     // an interface field: holds closedState{}, openState{}, ...
}

func NewDoor() *Door {
	return &Door{state: closedState{}}   // starting card
}

func (d *Door) Open() error {            // public button
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state.open(d)               // "read the card"
}

func (d *Door) State() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state.name()
}
```

**Notice: no `switch` anywhere in `Door`.** Each public method is three
lines: lock, delegate, unlock.

---

## 4. Two design rules that confuse beginners

### Rule A: **data lives in the context, not in the states**

Where does a door's "number of times opened" live? In **`Door`**, not in
`openState`.

- States are **rule cards**, not **storage boxes**. When you swap the
  card, the old card is thrown away. Anything stored in it is gone.
- So states are usually **empty structs**, and they reach the shared data
  through the `d *Door` parameter.

> If two states need the same number (a balance, a count, a stock map),
> it **must** live in the context.

### Rule B: **who decides the next state? The state itself**

The `closedState.open` method knows "after opening, I'm open", so **it**
sets `d.state = openState{}`. The context doesn't decide transitions; it
only delegates.

Sometimes the next state **depends on data** ("after this, go to A, or to B
if some count hit zero"). Put that check in a **small helper on the
context** that several states can call, instead of copying the `if` into
each state.

---

## 5. Concurrency: **lock once, at the door**

Many goroutines may press buttons at the same time. Every button reads and
writes `d.state` and the shared data, so **every public method locks**,
including read-only ones like `State()` (REVISION 8: reads race too).

### ⚠ Go's mutex is NOT re-entrant: the #1 State-pattern trap

```go
func (d *Door) Open() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state.open(d)      // lock is HELD while the state runs
}

func (closedState) open(d *Door) error {
	if d.State() == "closed" {  // 💥 State() calls d.mu.Lock() again
		...                      //    on a lock THIS goroutine already holds
	}
}
```

In Java, `synchronized` lets the same thread lock twice. **Go doesn't.**
The second `Lock()` waits for the first unlock, which waits for this
function to return, so it **waits forever**. There's no error, just a
frozen goroutine.

> **Rule:** public methods (Capitalised) **lock**. State methods and
> helpers (lowercase) **never lock**. They are always called with the lock
> **already held**, so they read fields directly (`d.state`, not
> `d.State()`).

Write it in a comment above the interface: *"called with d.mu held"*.

### The other two rules from the revision still apply

- **Check and act under one lock** (REVISION 8, Q1). Because the lock
  covers the whole button press, a state's "check stock, then decrement"
  is automatically safe. **Don't** split a button press into two locks.
- **No slow work under the lock** (Q2). A real motor or card terminal would
  need the reservation pattern. In this drill everything is in memory, so
  one lock per button is fine.

---

## 6. Asking "which state am I in?" (type assertion)

Sometimes the context needs to know the current state, for example "if
locked, do X":

```go
if _, ok := d.state.(lockedState); ok {   // comma-ok type assertion (Drill 5)
	d.state = closedState{}
}
```

Use this **sparingly**. If you write it in many places, you've rebuilt the
`switch` the pattern was meant to remove. It's fine for a rare, staff-only
operation.

---

## 7. What it costs to change things (an interview favourite)

| Change | State pattern | Switch in every method |
|---|---|---|
| **Add a new state** | Write 1 new struct with all methods. Edit only the states that **transition into** it. | Add a case to **every** method. |
| **Add a new action (button)** | Add a method to the interface, and then to **every** state struct. ⚠ | Write 1 new method with a switch. |

So the State pattern is great when **states change often and actions are
stable**. If actions are added all the time, it costs more. **Say this
trade-off out loud in interviews**; it shows you aren't just naming
patterns.

---

## 8. Do you even need it? (the Drill 5 lesson again)

| Situation | Choose |
|---|---|
| 2–3 states, simple rules, rarely changes | An `int` or `string` + `switch`. Honest, simple, and Go people won't blink. |
| Many states, each with real rules, states added over time | **State pattern** |
| Interview says "use the State pattern" | Use it, **and** mention the switch alternative with the trade-off. That's a senior answer. |

The set of states is **closed and yours** (Drill 5's rule), so a switch is
legitimate. The State pattern wins on **organisation** (each state's rules
in one place), not because a switch is "wrong".

---

## 9. TS / NestJS vs Go

| TS habit | Go habit |
|---|---|
| `abstract class State` with default methods | `interface` + every state writes all methods (no inheritance, no defaults) |
| `class Idle extends State` | `type idleState struct{}`, with no `implements` keyword (implicit, Drill 1) |
| `this.context.setState(new Open())` | `d.state = openState{}` (empty struct, no allocation) |
| Single-threaded JS, no locks | **Lock once in each public method; never in state methods** |
| `private` state classes | lowercase type names = unexported |

---

## 10. Your design-answer script for this drill

Before coding, answer these in chat, one at a time:

1. **What are the states?** List them.
2. **What are the actions** that behave differently per state? (Not every
   public method needs to go through the state. Which ones *don't*?)
3. **The interface:** its name, every method signature (name, params,
   returns), exported or not, and which file.
4. **The data:** what does the context (`Machine`) store? What do the states
   store?
5. **Transitions:** for each state and action, what's the next state? Where
   does the "idle or sold out?" decision live?
6. **Locking:** which methods lock, and which must never lock?

---

## 11. One-liners to memorise

1. **The context remembers which state it's in; the state decides what a
   button does.**
2. **One method per action; one struct per state.**
3. **Data lives in the context. States are empty rule cards.**
4. **The state performs the transition:** `m.state = nextState{}`.
5. **Public methods lock, state methods never do.** Go's mutex isn't
   re-entrant.
6. **New state: cheap. New action: touches every state.** Say the trade-off.
7. **A small closed set** can be a `switch`; the pattern buys organisation,
   not correctness.
