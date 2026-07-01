// Package state is the single source of truth for the booking and application
// state machines (spec §4). Transition tables declare which state changes are
// legal, who may perform them, and whether a reason is required; CanTransition
// validates a proposed change against them. The package is deliberately free of
// HTTP concerns — callers map its sentinel errors to API errors.
package state

import (
	"errors"
	"fmt"
	"slices"
)

// Actor is who is performing a transition.
type Actor string

const (
	ActorAccount Actor = "account" // the end user who owns the booking
	ActorStaff   Actor = "staff"   // an admin/manager/worker
	ActorSystem  Actor = "system"  // automated (payment webhook, job, cascade)
)

// Sentinel errors returned by CanTransition. Callers translate these to the
// appropriate API error (invalid → conflict, actor → forbidden, reason → 400).
var (
	ErrInvalidTransition = errors.New("invalid state transition")
	ErrActorNotAllowed   = errors.New("actor not allowed for this transition")
	ErrReasonRequired    = errors.New("a reason is required for this transition")
)

type transition struct {
	actors         []Actor
	requiresReason bool
}

type key struct{ from, to string }

// Machine is a validated set of transitions between string-valued states.
type Machine struct {
	name        string
	transitions map[key]transition
}

func newMachine(name string, defs []transitionDef) *Machine {
	m := &Machine{name: name, transitions: make(map[key]transition, len(defs))}
	for _, d := range defs {
		m.transitions[key{d.from, d.to}] = transition{actors: d.actors, requiresReason: d.requiresReason}
	}
	return m
}

type transitionDef struct {
	from, to       string
	actors         []Actor
	requiresReason bool
}

// Can reports whether actor may move from→to, enforcing the reason requirement.
// A nil return means the transition is allowed.
func (m *Machine) Can(from, to string, actor Actor, reason string) error {
	t, ok := m.transitions[key{from, to}]
	if !ok {
		return fmt.Errorf("%w: %s %q -> %q", ErrInvalidTransition, m.name, from, to)
	}
	if !slices.Contains(t.actors, actor) {
		return fmt.Errorf("%w: %s %q -> %q by %q", ErrActorNotAllowed, m.name, from, to, actor)
	}
	if t.requiresReason && reason == "" {
		return fmt.Errorf("%w: %s %q -> %q", ErrReasonRequired, m.name, from, to)
	}
	return nil
}
