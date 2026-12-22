package notification

// Default tells whether a category goes to a target when the person has not
// chosen otherwise: everything to the inbox; assignments, mentions and due
// dates also by email and to every channel.
func Default(c Category, t Target) bool {
	if t == TargetInbox {
		return true
	}
	return c == CategoryAssignments || c == CategoryMentions || c == CategoryDueDates
}

// Pref is one stored choice that differs from the default.
type Pref struct {
	Category Category
	Target   Target
	Enabled  bool
}

type prefKey struct {
	c Category
	t Target
}

// Prefs are a person's stored choices; the zero value has none.
type Prefs struct {
	stored map[prefKey]bool
}

// NewPrefs builds Prefs from stored choices.
func NewPrefs(stored []Pref) Prefs {
	p := Prefs{stored: make(map[prefKey]bool, len(stored))}
	for _, s := range stored {
		p.stored[prefKey{s.Category, s.Target}] = s.Enabled
	}
	return p
}

// Enabled tells whether category c goes to target t: the stored choice, else
// the default.
func (p Prefs) Enabled(c Category, t Target) bool {
	if on, ok := p.stored[prefKey{c, t}]; ok {
		return on
	}
	return Default(c, t)
}

// reach is where one person can get notifications right now: the inbox, email
// when it is set up, and their channels.
type reach struct {
	prefs    Prefs
	email    bool
	channels []Target
}

// wants tells whether category c goes anywhere at all.
func (r reach) wants(c Category) bool {
	return r.prefs.Enabled(c, TargetInbox) || r.elsewhere(c)
}

// elsewhere tells whether category c goes by email or to a channel.
func (r reach) elsewhere(c Category) bool {
	if r.email && r.prefs.Enabled(c, TargetEmail) {
		return true
	}
	for _, t := range r.channels {
		if r.prefs.Enabled(c, t) {
			return true
		}
	}
	return false
}
