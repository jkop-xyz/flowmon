package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jkop-xyz/flowmon/internal/diagnosis"
	"github.com/jkop-xyz/flowmon/internal/flowstore"
)

// Reports are scheduled summaries (issue #193). A Report is a schedule, a list of sections
// and Recipients; at its time Flowmon writes it for the period before and sends it, as an
// HTML email with a chart or as short Markdown for the other kinds of Channel.
//
// What a Report remembers lives in notification_state, so a restart neither forgets nor
// repeats it: "report:<id>:done" is the end of the last period it started, and
// "report:<id>:run" is that period's sends, each retried like a Rule's message.

// MaxReports is how many Reports there can be.
const MaxReports = 20

// ReportStore keeps Reports, what they sent and the Events they report on. *flowstore.Store
// implements it.
type ReportStore interface {
	NotificationReports(ctx context.Context) ([]flowstore.NotificationReport, error)
	PutNotificationReport(ctx context.Context, r flowstore.NotificationReport) error
	DeleteNotificationReport(ctx context.Context, id, statePrefix string) (bool, error)
	NotificationState(ctx context.Context, prefix string) (map[string]string, error)
	SetNotificationState(ctx context.Context, values map[string]string) error
	NotificationEvents(ctx context.Context, q flowstore.NotificationEventQuery) ([]flowstore.LoggedEvent, int, error)
	NotificationRules(ctx context.Context) ([]flowstore.NotificationRule, error)
	NotificationUsers(ctx context.Context) ([]flowstore.NotificationUser, error)
}

// ReportOptions configure Reports.
type ReportOptions struct {
	Store    ReportStore
	Channels Channels
	Sources  ReportSources
	// Name names a Device; nil uses its MAC.
	Name DeviceNamer
	// PublicURL returns the Public URL in effect, "" when unset.
	PublicURL func() string
	// Watermark is how long after a period ends its Rollups may still change; a Report
	// waits that long. Nil is none.
	Watermark func() time.Duration
	// Location is the server's time zone; nil uses time.Local.
	Location *time.Location
	Logger   *slog.Logger
	Now      func() time.Time
	// Backoff overrides DefaultBackoff, for tests.
	Backoff []time.Duration
}

// Reports stores Reports and sends them on schedule. It is a Detector: Check is called
// every DetectInterval.
type Reports struct {
	store     ReportStore
	channels  Channels
	src       ReportSources
	name      DeviceNamer
	publicURL func() string
	watermark func() time.Duration
	loc       *time.Location
	logger    *slog.Logger
	now       func() time.Time
	backoff   []time.Duration
	mu        sync.Mutex
}

// NewReports returns Reports.
func NewReports(o ReportOptions) *Reports {
	r := &Reports{store: o.Store, channels: o.Channels, src: o.Sources, name: o.Name, publicURL: o.PublicURL, watermark: o.Watermark,
		loc: o.Location, logger: o.Logger, now: o.Now, backoff: o.Backoff}
	if r.loc == nil {
		r.loc = time.Local
	}
	if r.logger == nil {
		r.logger = slog.Default()
	}
	if r.now == nil {
		r.now = time.Now
	}
	if r.publicURL == nil {
		r.publicURL = func() string { return "" }
	}
	if r.backoff == nil {
		r.backoff = DefaultBackoff
	}
	return r
}

// reportDef is a Report as the scheduler and the builder use it.
type reportDef struct {
	ID         string
	Name       string
	Enabled    bool
	Schedule   Schedule
	Sections   []Section
	Recipients []string
	Title      string
	Intro      string
	Created    time.Time
}

func defOf(s flowstore.NotificationReport) reportDef {
	d := reportDef{ID: s.ID, Name: s.Name, Enabled: s.Enabled, Title: s.Title, Intro: s.Intro, Created: s.Created,
		Schedule: Schedule{Frequency: Frequency(s.Frequency), Weekday: time.Weekday(s.Weekday), AtMinute: s.AtMinute}}
	_ = json.Unmarshal([]byte(s.Sections), &d.Sections)
	_ = json.Unmarshal([]byte(s.Recipients), &d.Recipients)
	return d
}

// ReportInput is a Report as the user edits it.
type ReportInput struct {
	Name       string    `json:"name"`
	Enabled    bool      `json:"enabled"`
	Frequency  Frequency `json:"frequency"`
	Weekday    int       `json:"weekday"`
	At         string    `json:"at"`
	Sections   []Section `json:"sections"`
	Recipients []string  `json:"recipients"`
	// Title and Intro are Message Templates; empty keeps the built-in wording.
	Title string `json:"title"`
	Intro string `json:"intro"`
}

// RunItem is what became of the Report's message for one Channel.
type RunItem struct {
	Channel     string `json:"channel"`
	ChannelName string `json:"channelName"`
	// User is the id of the user the message was for, when a user was named.
	User     string `json:"user,omitempty"`
	State    string `json:"state"`
	Attempts int    `json:"attempts"`
	// Error is why a failed or pending message wasn't sent, or why a suppressed one was
	// held back, in Flowmon's words.
	Error string `json:"error,omitempty"`
	// Diagnosis is a failed or pending message's Error, classified when it happened; one
	// stored before diagnoses were is classified from its text.
	Diagnosis *diagnosis.Diagnosis `json:"diagnosis,omitempty"`
	Next      *time.Time           `json:"next,omitempty"`
	SentAt    *time.Time           `json:"sentAt,omitempty"`
}

// RunView is the last time a Report was sent.
type RunView struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Started time.Time `json:"started"`
	Items   []RunItem `json:"items"`
}

// ReportView is a Report as the API shows it.
type ReportView struct {
	ID string `json:"id"`
	ReportInput
	// Schedule says the schedule in words.
	Schedule string `json:"schedule"`
	// Next is when it is sent next, nil while it is off.
	Next    *time.Time `json:"next,omitempty"`
	LastRun *RunView   `json:"lastRun,omitempty"`
	Created time.Time  `json:"created"`
	// Problem says why it can't be sent, such as that no Channel is picked.
	Problem string `json:"problem,omitempty"`
}

// ErrNoReport is an id that isn't a Report.
var ErrNoReport = errors.New("no such report")

type runItem struct {
	Channel string `json:"c"`
	// User is who the message is for when the Report named a user; Channel is empty for a
	// user who gets nothing.
	User     string `json:"u,omitempty"`
	State    string `json:"s"`
	Attempts int    `json:"a,omitempty"`
	Next     int64  `json:"n,omitempty"`
	Sent     int64  `json:"t,omitempty"`
	Error    string `json:"e,omitempty"`
	// Diagnosis is Error classified, as diagnosis.Stored keeps it; empty for none.
	Diagnosis string `json:"d,omitempty"`
}

type runState struct {
	From    int64     `json:"from"`
	To      int64     `json:"to"`
	Started int64     `json:"started"`
	Items   []runItem `json:"items"`
}

func doneKey(id string) string { return "report:" + id + ":done" }
func runKey(id string) string  { return "report:" + id + ":run" }
func statePrefix(id string) string {
	return "report:" + id + ":"
}

func (r *Reports) wm() time.Duration {
	if r.watermark == nil {
		return 0
	}
	return r.watermark()
}

// ready says whether a period's Rollups are final at now.
func (r *Reports) ready(p Period, now time.Time) bool { return !now.Before(p.To.Add(r.wm())) }

// lastComplete is the latest period that is final at now, for Send now and the preview:
// the one the next send covers when that period is over already, else the last one sent.
func (r *Reports) lastComplete(s Schedule, now time.Time) Period {
	run := s.Next(now, r.loc)
	for range 4 {
		if p := s.PeriodOf(run, r.loc); r.ready(p, now) {
			return p
		}
		run = s.Latest(run.Add(-time.Second), r.loc)
	}
	return s.PeriodOf(run, r.loc)
}

func newReportID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// check validates in and returns the stored form.
func (r *Reports) check(ctx context.Context, in ReportInput, id string, created time.Time) (flowstore.NotificationReport, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return flowstore.NotificationReport{}, invalid("name", "give the Report a name")
	}
	if len([]rune(name)) > 80 {
		return flowstore.NotificationReport{}, invalid("name", "the name is at most 80 characters")
	}
	var h, m int
	if _, err := fmt.Sscanf(in.At, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return flowstore.NotificationReport{}, invalid("at", "write the time as 08:00")
	}
	sch := Schedule{Frequency: in.Frequency, Weekday: time.Weekday(in.Weekday), AtMinute: h*60 + m}
	if err := sch.Validate(); err != nil {
		return flowstore.NotificationReport{}, err
	}
	if len(in.Sections) == 0 {
		return flowstore.NotificationReport{}, invalid("sections", "pick at least one section")
	}
	var secs []Section
	for _, s := range in.Sections {
		if !slices.ContainsFunc(sections, func(i SectionInfo) bool { return i.ID == s }) {
			return flowstore.NotificationReport{}, invalid("sections", "there is no section %q", s)
		}
		if !slices.Contains(secs, s) {
			secs = append(secs, s)
		}
	}
	rj, err := recipientsJSON(ctx, r.store, r.channels, in.Recipients)
	if err != nil {
		return flowstore.NotificationReport{}, err
	}
	if err := (EventKind{Sample: sampleHeader}).validate(MessageOverride{Title: in.Title, Body: in.Intro}, messageFuncs(nil)); err != nil {
		var inv *InvalidError
		if errors.As(err, &inv) && inv.Field == "body" {
			inv.Field = "intro"
		}
		return flowstore.NotificationReport{}, err
	}
	sj, _ := json.Marshal(secs)
	return flowstore.NotificationReport{ID: id, Name: name, Enabled: in.Enabled, Frequency: string(sch.Frequency), Weekday: int(sch.Weekday),
		AtMinute: sch.AtMinute, Sections: string(sj), Recipients: string(rj), Title: in.Title, Intro: in.Intro, Created: created, Updated: r.now().UTC()}, nil
}

var sampleHeader = ReportHeader{Name: "Weekly", Period: "30 Nov – 6 Dec 2026", Frequency: "weekly",
	From: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}

// Create stores a new Report. Its first send is the next time the schedule fires: periods
// before it are not sent.
func (r *Reports) Create(ctx context.Context, in ReportInput) (ReportView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	stored, err := r.store.NotificationReports(ctx)
	if err != nil {
		return ReportView{}, err
	}
	if len(stored) >= MaxReports {
		return ReportView{}, invalid("", "there are %d Reports already; delete one first", MaxReports)
	}
	now := r.now().UTC()
	rec, err := r.check(ctx, in, newReportID(), now)
	if err != nil {
		return ReportView{}, err
	}
	if err := r.store.PutNotificationReport(ctx, rec); err != nil {
		return ReportView{}, err
	}
	d := defOf(rec)
	if err := r.store.SetNotificationState(ctx, map[string]string{doneKey(d.ID): unixString(d.Schedule.PeriodOf(d.Schedule.Latest(now, r.loc), r.loc).To)}); err != nil {
		return ReportView{}, err
	}
	return r.view(ctx, rec, nil)
}

// Update replaces a Report. Periods already sent are not sent again, whatever the new schedule.
func (r *Reports) Update(ctx context.Context, id string, in ReportInput) (ReportView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, err := r.find(ctx, id)
	if err != nil {
		return ReportView{}, err
	}
	rec, err := r.check(ctx, in, id, old.Created)
	if err != nil {
		return ReportView{}, err
	}
	if err := r.store.PutNotificationReport(ctx, rec); err != nil {
		return ReportView{}, err
	}
	return r.view(ctx, rec, nil)
}

// Delete removes a Report and what it remembered.
func (r *Reports) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	ok, err := r.store.DeleteNotificationReport(ctx, id, statePrefix(id))
	if err == nil && !ok {
		return ErrNoReport
	}
	return err
}

func (r *Reports) find(ctx context.Context, id string) (flowstore.NotificationReport, error) {
	all, err := r.store.NotificationReports(ctx)
	if err != nil {
		return flowstore.NotificationReport{}, err
	}
	for _, s := range all {
		if s.ID == id {
			return s, nil
		}
	}
	return flowstore.NotificationReport{}, ErrNoReport
}

// List returns every Report, oldest first.
func (r *Reports) List(ctx context.Context) ([]ReportView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.store.NotificationReports(ctx)
	if err != nil {
		return nil, err
	}
	state, err := r.store.NotificationState(ctx, "report:")
	if err != nil {
		return nil, err
	}
	out := make([]ReportView, 0, len(all))
	for _, s := range all {
		v, err := r.view(ctx, s, state)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func (r *Reports) view(ctx context.Context, s flowstore.NotificationReport, state map[string]string) (ReportView, error) {
	if state == nil {
		var err error
		if state, err = r.store.NotificationState(ctx, statePrefix(s.ID)); err != nil {
			return ReportView{}, err
		}
	}
	d := defOf(s)
	v := ReportView{ID: s.ID, Schedule: d.Schedule.Describe(), Created: s.Created}
	v.Name, v.Enabled, v.Frequency, v.Weekday, v.Sections, v.Recipients, v.Title, v.Intro =
		s.Name, s.Enabled, d.Schedule.Frequency, int(d.Schedule.Weekday), d.Sections, d.Recipients, s.Title, s.Intro
	if v.Sections == nil {
		v.Sections = []Section{}
	}
	if v.Recipients == nil {
		v.Recipients = []string{}
	}
	v.At = fmt.Sprintf("%02d:%02d", s.AtMinute/60, s.AtMinute%60)
	if s.Enabled {
		n := d.Schedule.Next(r.now(), r.loc)
		v.Next = &n
	}
	chans := channelMap(r.channels.List())
	book, err := loadUserBook(ctx, r.store)
	if err != nil {
		return ReportView{}, err
	}
	usable := 0
	for _, t := range book.targets(d.Recipients, "", false, chans) {
		if c, ok := chans[t.Channel]; t.Reason == "" && ok && c.Enabled && c.Problem == "" {
			usable++
		}
	}
	if s.Enabled && usable == 0 {
		v.Problem = "No Channel or user that can be reached is picked, so it can't be sent."
	}
	var run runState
	if json.Unmarshal([]byte(state[runKey(s.ID)]), &run) == nil && run.To != 0 {
		rv := &RunView{From: time.Unix(run.From, 0).UTC(), To: time.Unix(run.To, 0).UTC(), Started: time.Unix(run.Started, 0).UTC(), Items: []RunItem{}}
		for _, it := range run.Items {
			ri := RunItem{Channel: it.Channel, ChannelName: chans[it.Channel].Name, User: it.User, State: it.State, Attempts: it.Attempts, Error: it.Error}
			if it.State != flowstore.DeliverySuppressed {
				ri.Diagnosis = diagnosis.Load(it.Diagnosis, it.Error)
			}
			if it.User != "" {
				ri.ChannelName = book.label(it.User, chans[it.Channel])
			} else if ri.ChannelName == "" {
				ri.ChannelName = "Deleted channel"
			}
			if it.Next != 0 && it.State == flowstore.DeliveryPending {
				t := time.Unix(it.Next, 0).UTC()
				ri.Next = &t
			}
			if it.Sent != 0 {
				t := time.Unix(it.Sent, 0).UTC()
				ri.SentAt = &t
			}
			rv.Items = append(rv.Items, ri)
		}
		v.LastRun = rv
	}
	return v, nil
}

// Check starts the Reports whose time has come and sends, or retries, their messages. It
// starts a period once: it records the end of the period before sending anything, so a
// period missed while Flowmon was down is sent once when it starts, and never twice.
func (r *Reports) Check(ctx context.Context, now time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.store.NotificationReports(ctx)
	if err != nil {
		return err
	}
	state, err := r.store.NotificationState(ctx, "report:")
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range all {
		d := defOf(s)
		var run runState
		_ = json.Unmarshal([]byte(state[runKey(d.ID)]), &run)
		var done int64
		fmt.Sscan(state[doneKey(d.ID)], &done)
		set := map[string]string{}
		if d.Enabled {
			p := d.Schedule.PeriodOf(d.Schedule.Latest(now, r.loc), r.loc)
			if p.To.Unix() > done && r.ready(p, now) {
				run = runState{From: p.From.Unix(), To: p.To.Unix(), Started: now.Unix()}
				book, err := loadUserBook(ctx, r.store)
				if err != nil {
					errs = append(errs, err)
					continue
				}
				for _, t := range book.targets(d.Recipients, "", false, channelMap(r.channels.List())) {
					it := runItem{Channel: t.Channel, User: t.User, State: flowstore.DeliveryPending, Next: now.Unix()}
					if t.Reason != "" {
						it.State, it.Error, it.Next = flowstore.DeliverySuppressed, t.Reason, 0
					}
					run.Items = append(run.Items, it)
				}
				set[doneKey(d.ID)] = unixString(p.To)
				set[runKey(d.ID)] = marshalRun(run)
				if err := r.store.SetNotificationState(ctx, set); err != nil {
					errs = append(errs, err)
					continue
				}
				r.logger.Info("report started", "report", d.ID, "name", d.Name, "from", p.From, "to", p.To, "channels", len(d.Recipients))
				clear(set)
			}
		} else if p := d.Schedule.PeriodOf(d.Schedule.Latest(now, r.loc), r.loc); p.To.Unix() > done {
			// Switched off: skip the period, so switching on doesn't send an old one.
			if err := r.store.SetNotificationState(ctx, map[string]string{doneKey(d.ID): unixString(p.To)}); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		if !d.Enabled || r.sendDue(ctx, d, &run, now) == nil {
			continue
		}
		if err := r.store.SetNotificationState(ctx, map[string]string{runKey(d.ID): marshalRun(run)}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func marshalRun(run runState) string {
	b, _ := json.Marshal(run)
	return string(b)
}

// sendDue tries the pending items of run that are due, and returns run when it changed.
func (r *Reports) sendDue(ctx context.Context, d reportDef, run *runState, now time.Time) *runState {
	var due []int
	for i, it := range run.Items {
		if it.State == flowstore.DeliveryPending && it.Next <= now.Unix() {
			due = append(due, i)
		}
	}
	if len(due) == 0 {
		return nil
	}
	p := Period{From: time.Unix(run.From, 0), To: time.Unix(run.To, 0)}
	set := &messageSet{r: r, ctx: ctx, d: d, p: p}
	chans := channelMap(r.channels.List())
	book, berr := loadUserBook(ctx, r.store)
	for _, i := range due {
		it := &run.Items[i]
		it.Attempts++
		serr := berr
		var msgs reportMessages
		if serr == nil {
			msgs, serr = set.get(book.readsLogs(it.User))
		}
		skip := ""
		if serr == nil {
			msg := msgs.short
			if chans[it.Channel].Kind == KindEmail {
				msg = msgs.full
			}
			if it.User != "" {
				// A message for a user is checked again as it goes, as an Event's is.
				var address string
				if address, skip = book.stillWanted(it.User, "", false, chans[it.Channel]); skip == "" && chans[it.Channel].Kind == KindEmail {
					msg.To = []string{address}
				}
			}
			if skip == "" {
				serr = r.channels.SendMessage(ctx, it.Channel, msg)
			}
			if ctx.Err() != nil {
				it.Attempts--
				continue
			}
		}
		switch {
		case skip != "":
			it.State, it.Error, it.Diagnosis, it.Next = flowstore.DeliverySuppressed, skip, "", 0
			r.logger.Info("report for a user not sent", "report", d.ID, "user", it.User, "reason", skip)
		case serr == nil:
			it.State, it.Sent, it.Error, it.Diagnosis, it.Next = flowstore.DeliverySent, now.Unix(), "", "", 0
			r.logger.Info("report sent", "report", d.ID, "name", d.Name, "channel", it.Channel)
		case permanent(serr) || it.Attempts > len(r.backoff):
			it.State, it.Error, it.Diagnosis, it.Next = flowstore.DeliveryFailed, truncate(serr.Error()), diagnosis.Classify(serr).Stored(), 0
			r.logger.Warn("report failed", "report", d.ID, "channel", it.Channel, "attempts", it.Attempts, "err", serr)
		default:
			it.Error, it.Diagnosis, it.Next = truncate(serr.Error()), diagnosis.Classify(serr).Stored(), now.Add(r.backoff[it.Attempts-1]).Unix()
			r.logger.Warn("report not sent; will try again", "report", d.ID, "channel", it.Channel, "attempts", it.Attempts, "err", serr)
		}
	}
	return run
}

type reportMessages struct{ full, short Message }

// messageSet writes a Report for a period once for readers of logs and once, only if asked,
// without the log Rules' Events, for users who may not read logs. Channels named directly
// get the first: whoever picked them can read logs.
type messageSet struct {
	r   *Reports
	ctx context.Context
	d   reportDef
	p   Period
	got [2]*reportMessages
	err [2]error
}

func (m *messageSet) get(logs bool) (reportMessages, error) {
	i := 0
	if logs {
		i = 1
	}
	if m.got[i] == nil && m.err[i] == nil {
		msgs, err := m.r.messages(m.ctx, m.d, m.p, logs)
		m.got[i], m.err[i] = &msgs, err
	}
	if m.err[i] != nil {
		return reportMessages{}, m.err[i]
	}
	return *m.got[i], nil
}

// readsLogs says a Report for this user may carry log Rules' Events; "" is a Channel named directly.
func (b userBook) readsLogs(user string) bool { return user == "" || b.users[user].ReadsLogs }

// messages writes a Report for a period, as the email and the chat Messages.
func (r *Reports) messages(ctx context.Context, d reportDef, p Period, logs bool) (reportMessages, error) {
	b, err := r.build(ctx, d, p, logs)
	if err != nil {
		return reportMessages{}, err
	}
	event, _ := json.Marshal(map[string]any{"report": map[string]any{"id": d.ID, "name": d.Name, "from": p.From.UTC(), "to": p.To.UTC()}})
	base := Message{Title: b.Title, Priority: Normal, Link: b.Link, Event: event, Thread: "report:" + d.ID}
	full, short := base, base
	full.Body, short.Body = b.Full, b.Short
	if b.Chart != nil {
		full.Images = []Image{{CID: chartCID, PNG: b.Chart}}
	}
	return reportMessages{full, short}, nil
}

// SendResult is the answer of one Channel to Send now.
type SendResult struct {
	Channel     string `json:"channel"`
	ChannelName string `json:"channelName"`
	OK          bool   `json:"ok"`
	Message     string `json:"message"`
}

// SendNow sends the Report for the last complete period to its Recipients, once, now. It
// changes nothing it remembers: the schedule still sends its own periods.
func (r *Reports) SendNow(ctx context.Context, id string) ([]SendResult, error) {
	s, err := r.find(ctx, id)
	if err != nil {
		return nil, err
	}
	d := defOf(s)
	set := &messageSet{r: r, ctx: ctx, d: d, p: r.lastComplete(d.Schedule, r.now())}
	var out []SendResult
	chans := channelMap(r.channels.List())
	book, err := loadUserBook(ctx, r.store)
	if err != nil {
		return nil, err
	}
	for _, t := range book.targets(d.Recipients, "", false, chans) {
		c := chans[t.Channel]
		name := c.Name
		if t.User != "" {
			name = book.label(t.User, c)
		}
		res := SendResult{Channel: t.Channel, ChannelName: name, OK: true, Message: "Sent."}
		msgs, err := set.get(book.readsLogs(t.User))
		if err != nil {
			return nil, err
		}
		msg := msgs.short
		if c.Kind == KindEmail {
			msg = msgs.full
		}
		switch {
		case t.Reason != "":
			res.OK, res.Message = false, t.Reason
		default:
			var skip string
			if t.User != "" {
				var address string
				if address, skip = book.stillWanted(t.User, "", false, c); skip == "" && c.Kind == KindEmail {
					msg.To = []string{address}
				}
			}
			if skip != "" {
				res.OK, res.Message = false, skip
			} else if err := r.channels.SendMessage(ctx, t.Channel, msg); err != nil {
				res.OK, res.Message = false, err.Error()
			}
		}
		out = append(out, res)
	}
	if len(out) == 0 {
		return nil, invalid("recipients", "pick a Channel to send it to")
	}
	return out, nil
}

// ReportPreview is a Report written for the last complete period.
type ReportPreview struct {
	Title string    `json:"title"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
	// HTML is the email as it would look, its chart inline.
	HTML string `json:"html"`
	// Markdown is what chat Channels get.
	Markdown string `json:"markdown"`
}

// Preview writes a Report as the user has it in the editor, saved or not, for the last
// complete period, without sending it.
func (r *Reports) Preview(ctx context.Context, in ReportInput) (ReportPreview, error) {
	rec, err := r.check(ctx, in, "preview", r.now())
	if err != nil {
		return ReportPreview{}, err
	}
	d := defOf(rec)
	p := r.lastComplete(d.Schedule, r.now())
	b, err := r.build(ctx, d, p, true)
	if err != nil {
		return ReportPreview{}, err
	}
	m := Message{Title: b.Title, Body: b.Full, Link: b.Link}
	if b.Chart != nil {
		m.Images = []Image{{CID: chartCID, PNG: b.Chart}}
	}
	h := EmailHTML(m)
	if b.Chart != nil {
		h = strings.ReplaceAll(h, "cid:"+chartCID, "data:image/png;base64,"+base64Std(b.Chart))
	}
	return ReportPreview{Title: b.Title, From: p.From, To: p.To, HTML: h, Markdown: b.Short}, nil
}
