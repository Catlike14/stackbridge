package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/app"
	"github.com/Catlike14/stackbridge/internal/catalog"
	"github.com/Catlike14/stackbridge/internal/gap"
	"github.com/Catlike14/stackbridge/internal/path"
	"github.com/Catlike14/stackbridge/internal/profile"
	"github.com/Catlike14/stackbridge/internal/store"
)

type skillLevelDTO struct {
	SkillID int `json:"skill_id"`
	Level   int `json:"level"`
}

type goalDTO struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type profileDTO struct {
	ID              int64           `json:"id,omitempty"`
	Name            string          `json:"name"`
	YearsExperience int             `json:"years_experience"`
	HomeSkillID     int             `json:"home_skill_id"`
	Skills          []skillLevelDTO `json:"skills"`
	Goal            *goalDTO        `json:"goal,omitempty"`
	DailyMinutes    int             `json:"daily_minutes"`
	StudyTime       string          `json:"study_time,omitempty"`
}

func toProfileDTO(p profile.Profile) profileDTO {
	d := profileDTO{
		ID: p.ID, Name: p.Name, YearsExperience: p.YearsExperience, HomeSkillID: p.HomeSkillID,
		DailyMinutes: p.DailyMinutes, StudyTime: p.StudyTime, Skills: []skillLevelDTO{},
	}
	for _, s := range p.Skills {
		d.Skills = append(d.Skills, skillLevelDTO{SkillID: s.SkillID, Level: int(s.Level)})
	}
	if p.Goal.Kind != "" {
		d.Goal = &goalDTO{Kind: string(p.Goal.Kind), Text: p.Goal.Text}
	}
	return d
}

// profile converts the DTO to a domain profile; a nil goal keeps prev's goal.
func (d profileDTO) profile(prev profile.Goal) profile.Profile {
	p := profile.Profile{
		Name: d.Name, YearsExperience: d.YearsExperience, HomeSkillID: d.HomeSkillID,
		DailyMinutes: d.DailyMinutes, StudyTime: d.StudyTime, Goal: prev,
	}
	for _, s := range d.Skills {
		p.Skills = append(p.Skills, profile.SkillLevel{SkillID: s.SkillID, Level: profile.Level(s.Level)})
	}
	if d.Goal != nil {
		p.Goal = profile.Goal{Kind: profile.GoalKind(d.Goal.Kind), Text: d.Goal.Text}
	}
	return p
}

type requirementDTO struct {
	SkillID int    `json:"skill_id"`
	Name    string `json:"name"`
	Level   int    `json:"level"`
}

type goalRequest struct {
	TemplateID string `json:"template_id"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
}

type goalResponse struct {
	Requirements []requirementDTO `json:"requirements"`
	AI           bool             `json:"ai"`
	Provider     string           `json:"provider"`
	Fallback     string           `json:"fallback,omitempty"`
}

type gapDTO struct {
	SkillID int    `json:"skill_id"`
	Name    string `json:"name"`
	Current int    `json:"current_level"`
	Target  int    `json:"target_level"`
	Source  string `json:"source"`
}

type addGapRequest struct {
	SkillID int `json:"skill_id"`
	Level   int `json:"level"`
}

type stepDTO struct {
	Key             string   `json:"key"`
	SkillID         int      `json:"skill_id"`
	Title           string   `json:"title"`
	Level           int      `json:"level"`
	BaseMinutes     int      `json:"base_minutes"`
	Minutes         int      `json:"minutes"`
	Mode            string   `json:"mode"`
	Reason          string   `json:"reason,omitempty"`
	EvidenceSkillID int      `json:"evidence_skill_id,omitempty"`
	Resource        string   `json:"resource,omitempty"`
	Requires        []string `json:"requires"`
	Status          string   `json:"status"`
	DoneMinutes     int      `json:"done_minutes"`
}

type pathDTO struct {
	Version  int       `json:"version"`
	Source   string    `json:"source"`
	Provider string    `json:"provider,omitempty"`
	Steps    []stepDTO `json:"steps"`
}

type diffDTO struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Moved   []string `json:"moved"`
	Kept    int      `json:"kept"`
}

type totalsDTO struct {
	Remaining int `json:"remaining_minutes"`
	Planned   int `json:"planned_minutes"`
	Saved     int `json:"saved_minutes"`
}

type pathResponse struct {
	pathDTO
	Totals totalsDTO `json:"totals"`
	Next   string    `json:"next_step,omitempty"`
	Diff   *diffDTO  `json:"diff,omitempty"`
	Plan   planDTO   `json:"plan"`
}

type sessionItemDTO struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Minutes int    `json:"minutes"`
	Part    int    `json:"part"`
	Parts   int    `json:"parts"`
}

type planDTO struct {
	Today      []sessionItemDTO `json:"today"`
	Finish     string           `json:"finish"`
	MissedDays int              `json:"missed_days"`
	SlipDays   int              `json:"slip_days"`
}

func toPlanDTO(p path.Plan) planDTO {
	out := planDTO{
		Today:  make([]sessionItemDTO, 0, len(p.Today.Items)),
		Finish: p.Finish.Format("2006-01-02"), MissedDays: p.MissedDays, SlipDays: p.SlipDays,
	}
	for _, it := range p.Today.Items {
		out.Today = append(out.Today, sessionItemDTO{Key: it.Key, Title: it.Title, Minutes: it.Minutes, Part: it.Part, Parts: it.Parts})
	}
	return out
}

type regenerateRequest struct {
	Base int  `json:"base"`
	AI   bool `json:"ai"`
}

type regenerateResponse struct {
	Path     pathDTO `json:"path"`
	Diff     diffDTO `json:"diff"`
	AI       bool    `json:"ai"`
	Provider string  `json:"provider,omitempty"`
	Fallback string  `json:"fallback,omitempty"`
}

type stepStatusRequest struct {
	Status string `json:"status"`
}

type debateRequest struct {
	Message string `json:"message"`
}

type debateResponse struct {
	Verdict  string   `json:"verdict"`
	Message  string   `json:"message"`
	Order    []string `json:"order,omitempty"`
	AI       bool     `json:"ai"`
	Provider string   `json:"provider,omitempty"`
	Fallback string   `json:"fallback,omitempty"`
}

type skillDTO struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	ParentID int    `json:"parent_id,omitempty"`
}

type runDTO struct {
	ID           int64     `json:"id"`
	Feature      string    `json:"feature"`
	Provider     string    `json:"provider"`
	Outcome      string    `json:"outcome"`
	ErrorClass   string    `json:"error_class,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	LatencyMS    int64     `json:"latency_ms"`
	InputTokens  int       `json:"input_tokens"`
	OutputTokens int       `json:"output_tokens"`
	At           time.Time `json:"at"`
}

func toStepDTOs(steps []path.Step) []stepDTO {
	out := make([]stepDTO, 0, len(steps))
	for _, s := range steps {
		req := s.Requires
		if req == nil {
			req = []string{}
		}
		out = append(out, stepDTO{
			Key: s.Key, SkillID: s.SkillID, Title: s.Title, Level: int(s.Level),
			BaseMinutes: s.BaseMinutes, Minutes: s.Minutes, Mode: string(s.Mode), Reason: s.Reason,
			EvidenceSkillID: s.EvidenceSkillID, Resource: s.Resource, Requires: req, Status: string(s.Status), DoneMinutes: s.DoneMinutes,
		})
	}
	return out
}

func toPathDTO(p path.Path) pathDTO {
	return pathDTO{Version: p.Version, Source: p.Source, Provider: p.Provider, Steps: toStepDTOs(p.Steps)}
}

func toDiffDTO(d path.Diff) diffDTO {
	nz := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return diffDTO{Added: nz(d.Added), Removed: nz(d.Removed), Moved: nz(d.Moved), Kept: d.Kept}
}

func (s *server) requirementDTOs(rs []catalog.Requirement) []requirementDTO {
	out := make([]requirementDTO, 0, len(rs))
	for _, r := range rs {
		name := ""
		if sk, ok := s.svc.Graph.Skill(r.SkillID); ok {
			name = sk.Name
		}
		out = append(out, requirementDTO{SkillID: r.SkillID, Name: name, Level: int(r.Level)})
	}
	return out
}

func toGapDTOs(gs []gap.Gap) []gapDTO {
	out := make([]gapDTO, 0, len(gs))
	for _, g := range gs {
		out = append(out, gapDTO{SkillID: g.SkillID, Name: g.Name, Current: int(g.Current), Target: int(g.Target), Source: string(g.Source)})
	}
	return out
}

// apiFail writes err as a JSON error with the mapped status.
func (s *server) apiFail(w http.ResponseWriter, r *http.Request, err error) {
	status := statusFor(err)
	if status == http.StatusInternalServerError {
		s.log.Error("api handler failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	writeJSON(w, status, map[string]string{"error": userMessage(err)})
}

// decode reads a strict JSON body of at most maxBody bytes.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeJSON(http.MaxBytesReader(w, r.Body, maxBody), v)
}

// decodeJSON reads one strict JSON document from rd.
func decodeJSON(rd io.Reader, v any) error {
	dec := json.NewDecoder(rd)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return fmt.Errorf("%w: invalid JSON body", errBadRequest)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: unexpected data after JSON body", errBadRequest)
	}
	return nil
}

func (s *server) apiListProfiles(w http.ResponseWriter, r *http.Request) {
	ps, err := s.svc.Profiles(r.Context())
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	out := make([]profileDTO, 0, len(ps))
	for _, p := range ps {
		out = append(out, toProfileDTO(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) apiCreateProfile(w http.ResponseWriter, r *http.Request) {
	var in profileDTO
	if err := decode(w, r, &in); err != nil {
		s.apiFail(w, r, err)
		return
	}
	id, err := s.svc.CreateProfile(r.Context(), in.profile(profile.Goal{}))
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/profiles/"+itoa(id))
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *server) apiGetProfile(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	p, err := s.svc.Profile(r.Context(), id)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toProfileDTO(p))
}

func (s *server) apiUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in profileDTO
	if err == nil {
		err = decode(w, r, &in)
	}
	var cur profile.Profile
	if err == nil {
		cur, err = s.svc.Profile(r.Context(), id)
	}
	if err == nil {
		p := in.profile(cur.Goal)
		p.Goal = cur.Goal // the goal is only changed through the goal endpoint
		p.ID = id
		err = s.svc.UpdateProfile(r.Context(), p)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	s.apiGetProfile(w, r)
}

func (s *server) apiSetGoal(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in goalRequest
	if err == nil {
		err = decode(w, r, &in)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	res, err := s.svc.SetGoal(r.Context(), id, profile.Goal{Kind: profile.GoalKind(in.Kind), Text: in.Text}, in.TemplateID)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, goalResponse{
		Requirements: s.requirementDTOs(res.Value), AI: res.AI, Provider: res.Provider, Fallback: res.Fallback,
	})
}

func (s *server) apiGaps(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var gaps []gap.Gap
	if err == nil {
		gaps, err = s.svc.Gaps(r.Context(), id)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toGapDTOs(gaps))
}

func (s *server) apiAddGap(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in addGapRequest
	if err == nil {
		err = decode(w, r, &in)
	}
	if err == nil {
		err = s.svc.AddGap(r.Context(), id, in.SkillID, profile.Level(in.Level))
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	gaps, err := s.svc.Gaps(r.Context(), id)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toGapDTOs(gaps))
}

func (s *server) apiRemoveGap(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var skill int
	if err == nil {
		if skill, err = strconv.Atoi(r.PathValue("skill")); err != nil {
			err = invalid("bad skill id")
		}
	}
	if err == nil {
		err = s.svc.RemoveGap(r.Context(), id, skill)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// apiDeleteTopics forgets the AI-written topics of a skill.
func (s *server) apiDeleteTopics(w http.ResponseWriter, r *http.Request) {
	skill, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		s.apiFail(w, r, invalid("bad skill id"))
		return
	}
	if err := s.svc.DeleteGeneratedTopics(r.Context(), skill); err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) apiPath(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var d app.Dashboard
	if err == nil {
		d, err = s.svc.Dashboard(r.Context(), id)
	}
	if err == nil && !d.HasPath {
		err = fmt.Errorf("no path yet: %w", store.ErrNotFound)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	out := pathResponse{
		pathDTO: toPathDTO(d.Path),
		Totals:  totalsDTO{Remaining: d.Remaining, Planned: d.Planned, Saved: d.Saved},
		Plan:    toPlanDTO(d.Plan),
	}
	if d.HasNext {
		out.Next = d.Next.Key
	}
	if d.Diff != nil {
		df := toDiffDTO(*d.Diff)
		out.Diff = &df
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) apiRegenerate(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in regenerateRequest
	if err == nil {
		err = decode(w, r, &in)
	}
	var res app.Regenerated
	if err == nil {
		res, err = s.svc.Regenerate(r.Context(), id, in.Base, in.AI)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, regenerateResponse{
		Path: toPathDTO(res.Path), Diff: toDiffDTO(res.Diff), AI: res.AI, Provider: res.Provider, Fallback: res.Fallback,
	})
}

func (s *server) apiStep(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in stepStatusRequest
	if err == nil {
		err = decode(w, r, &in)
	}
	var st path.Status
	if err == nil {
		st, err = parseStatus(in.Status)
	}
	if err == nil {
		err = s.svc.SetStepStatus(r.Context(), id, r.PathValue("key"), st)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type progressRequest struct {
	Minutes int `json:"minutes"`
}

func (s *server) apiProgress(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in progressRequest
	if err == nil {
		err = decode(w, r, &in)
	}
	var step path.Step
	if err == nil {
		step, err = s.svc.CompletePart(r.Context(), id, r.PathValue("key"), in.Minutes)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toStepDTOs([]path.Step{step})[0])
}

func (s *server) apiDebate(w http.ResponseWriter, r *http.Request) {
	id, err := profileID(r)
	var in debateRequest
	if err == nil {
		err = decode(w, r, &in)
	}
	var res app.DebateResult
	if err == nil {
		res, err = s.svc.Debate(r.Context(), id, in.Message)
	}
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, debateResponse{
		Verdict: res.Reply.Value.Verdict, Message: res.Reply.Value.Message, Order: res.Reply.Value.Order,
		AI: res.Reply.AI, Provider: res.Reply.Provider, Fallback: res.Reply.Fallback,
	})
}

func (s *server) apiSkills(w http.ResponseWriter, r *http.Request) {
	const limit = 20
	out := []skillDTO{}
	if q := r.URL.Query().Get("q"); q != "" {
		for _, sk := range s.svc.Graph.Search(q, limit) {
			out = append(out, skillDTO{ID: sk.ID, Name: sk.Name, ParentID: sk.ParentID})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) apiRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.svc.Runs(r.Context(), runLimit)
	if err != nil {
		s.apiFail(w, r, err)
		return
	}
	out := make([]runDTO, 0, len(runs))
	for _, run := range runs {
		out = append(out, toRunDTO(run))
	}
	writeJSON(w, http.StatusOK, out)
}

func toRunDTO(r agent.Run) runDTO {
	return runDTO{
		ID: r.ID, Feature: r.Feature, Provider: r.Provider, Outcome: string(r.Outcome),
		ErrorClass: r.ErrorClass, Detail: r.Detail, LatencyMS: r.Latency.Milliseconds(),
		InputTokens: r.Usage.InputTokens, OutputTokens: r.Usage.OutputTokens, At: r.At,
	}
}
