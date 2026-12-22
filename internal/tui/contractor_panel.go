package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/rock-lab/fedlite/internal/config"
	"github.com/rock-lab/fedlite/internal/contractor"
)

type contractorStep int

const (
	contractorFormat contractorStep = iota
	contractorName
	contractorExecutable
	contractorArguments
	contractorFolder
	contractorTimeout
	contractorExitCode
	contractorApprovalMode
	contractorApprovalView
	contractorAllowReply
	contractorDenyReply
	contractorReview
)

var contractorPresets = contractor.SetupPresets()

var contractorLabels = [...]string{
	"contractor_field_format", "contractor_field_name", "contractor_field_executable", "contractor_field_arguments",
	"contractor_field_folder", "contractor_field_timeout", "contractor_field_exit_code",
	"contractor_field_approval_mode", "contractor_field_approval_view", "contractor_field_allow_reply",
	"contractor_field_deny_reply", "contractor_field_review",
}

var contractorApprovalModes = []string{contractor.ApprovalAsk, contractor.ApprovalDefer, contractor.ApprovalStop, contractor.ApprovalYOLO}
var contractorApprovalViews = []string{contractor.ApprovalCompact, contractor.ApprovalFull}

const contractorProfileRow = 2 // Add and Delete precede the saved profiles.

type contractorPanel struct {
	profiles           []contractor.Profile
	draft              *contractor.Profile
	deleteProfile      *contractor.Profile
	deleteCursor       int
	deletePicker       bool
	deleteIndex        int
	original           string
	home               string
	step               contractorStep
	cursor, listCursor int
	argEdit            int
	editingArg         bool
	input              textinput.Model
	err                string
	cancel             context.CancelFunc
	cancelled          bool
}

type contractorTestResult struct {
	panel *contractorPanel
	err   error
}

func (m *Model) contractorCommand(args []string) tea.Cmd {
	p := &contractorPanel{profiles: config.ConfiguredContractors(), input: textinput.New(), home: m.orch.Paths.WorkspaceDir()}
	p.input.CharLimit = 8192
	switch {
	case len(args) == 0 || len(args) == 1 && args[0] == "list":
	case len(args) == 1 && args[0] == "add":
		p.draft = &contractor.Profile{}
	case len(args) == 1 && args[0] == "delete":
		p.pickContractorToDelete()
	case len(args) == 2 && (args[0] == "edit" || args[0] == "delete"):
		index := slices.IndexFunc(p.profiles, func(profile contractor.Profile) bool { return profile.Name == args[1] })
		if index < 0 {
			return m.showToast(toastError, uiText("contractor_settings_missing"))
		}
		if args[0] == "delete" {
			p.confirmContractorDelete(index)
		} else {
			p.edit(index)
		}
	default:
		return m.showToast(toastInfo, uiText("contractor_manager_usage"))
	}
	m.contractorPanel, m.overlay = p, overlayContractors
	m.syncLayout()
	return nil
}

func (p *contractorPanel) edit(index int) {
	profile := p.profiles[index]
	profile.Arguments = slices.Clone(profile.Arguments)
	p.listCursor = index + contractorProfileRow
	p.step, p.err = contractorFormat, ""
	p.draft, p.original = &profile, profile.Fingerprint("")
	p.cursor = max(0, slices.IndexFunc(contractorPresets, func(preset contractor.SetupPreset) bool {
		return preset.Format == profile.Format
	}))
}

func (p *contractorPanel) add() {
	p.draft = &contractor.Profile{}
	p.step, p.cursor, p.err = contractorFormat, 0, ""
}

func (p *contractorPanel) pickContractorToDelete() {
	if len(p.profiles) == 0 {
		p.err = uiText("no_items_found")
		return
	}
	p.deletePicker, p.deleteIndex, p.err = true, 0, ""
}

func (p *contractorPanel) confirmContractorDelete(index int) {
	if index < 0 || index >= len(p.profiles) {
		return
	}
	p.listCursor = index + contractorProfileRow
	p.deleteProfile, p.deleteCursor, p.err = &p.profiles[index], 0, ""
}

func (p *contractorPanel) lastListRow() int {
	if len(p.profiles) == 0 {
		return 0
	}
	return len(p.profiles) + contractorProfileRow - 1
}

func (p *contractorPanel) move(step contractorStep) tea.Cmd {
	if (step == contractorAllowReply || step == contractorDenyReply) && !p.draft.SupportsLiteralApproval() {
		if step > p.step {
			step = contractorReview
		} else {
			step = contractorApprovalView
		}
	}
	p.step, p.cursor, p.err = step, 0, ""
	p.input.Blur()
	p.input.Reset()
	if step == contractorFormat {
		for i, preset := range contractorPresets {
			if preset.Format == p.draft.Format {
				p.cursor = i
				break
			}
		}
	}
	if step == contractorApprovalMode {
		p.cursor = max(0, slices.Index(contractorApprovalModes, p.draft.EffectiveApprovalMode()))
	}
	if step == contractorApprovalView {
		p.cursor = max(0, slices.Index(contractorApprovalViews, p.draft.EffectiveApprovalView()))
	}
	if step == contractorName && p.original != "" {
		return nil
	}
	switch step {
	case contractorName:
		p.input.SetValue(p.draft.Name)
	case contractorExecutable:
		p.input.SetValue(p.draft.Executable)
	case contractorFolder:
		p.input.SetValue(p.draft.Folder)
	case contractorAllowReply:
		p.input.SetValue(p.draft.ApprovalReply)
	case contractorDenyReply:
		p.input.SetValue(p.draft.DenialReply)
	case contractorTimeout:
		if p.draft.TimeoutSeconds != 0 {
			p.input.SetValue(strconv.Itoa(p.draft.TimeoutSeconds))
		}
	case contractorExitCode:
		if p.draft.PermissionExitCode != 0 {
			p.input.SetValue(strconv.Itoa(p.draft.PermissionExitCode))
		}
	default:
		return nil
	}
	p.input.CursorEnd()
	return p.input.Focus()
}

func (m *Model) contractorKey(key tea.KeyMsg) tea.Cmd {
	p := m.contractorPanel
	if p == nil {
		return nil
	}
	if p.cancel != nil {
		if !key.Paste && key.Type == tea.KeyEsc {
			p.cancelled = true
			p.cancel()
		}
		return nil
	}
	if p.deleteProfile != nil {
		if key.Paste {
			return nil
		}
		switch key.String() {
		case "esc":
			p.deleteProfile = nil
		case "up", "k":
			p.deleteCursor = 0
		case "down", "j":
			p.deleteCursor = 1
		case "enter":
			profile := p.deleteProfile
			p.deleteProfile = nil
			if p.deleteCursor == 1 {
				p.deletePicker = false
				return m.deleteContractor(p, *profile)
			}
		}
		return nil
	}
	if p.deletePicker {
		if !key.Paste {
			switch key.String() {
			case "esc":
				p.deletePicker = false
			case "up", "k":
				p.deleteIndex = max(0, p.deleteIndex-1)
			case "down", "j":
				p.deleteIndex = min(len(p.profiles)-1, p.deleteIndex+1)
			case "enter":
				p.confirmContractorDelete(p.deleteIndex)
			}
		}
		return nil
	}
	if p.draft == nil {
		if key.Paste {
			return nil
		}
		switch key.String() {
		case "esc":
			m.contractorPanel, m.overlay = nil, overlayNone
			m.syncLayout()
		case "up", "k":
			p.listCursor = max(0, p.listCursor-1)
		case "down", "j":
			p.listCursor = min(p.lastListRow(), p.listCursor+1)
		case "enter":
			switch p.listCursor {
			case 0:
				p.add()
			case 1:
				p.pickContractorToDelete()
			default:
				p.edit(p.listCursor - contractorProfileRow)
			}
		case "a":
			p.add()
		case "ctrl+d", "delete", "d":
			p.confirmContractorDelete(p.listCursor - contractorProfileRow)
		}
		return nil
	}
	if !key.Paste {
		switch key.String() {
		case "esc":
			if p.editingArg {
				p.editingArg = false
				p.input.Blur()
				p.input.Reset()
				return nil
			}
			if p.step > contractorFormat {
				return p.move(p.step - 1)
			}
			p.draft, p.original, p.err, p.cursor = nil, "", "", 0
			return nil
		case "enter":
			return m.advanceContractor(p)
		case "down", "up":
			if p.step == contractorReview {
				if key.String() == "down" {
					p.cursor = min(len(p.reviewRows())-1, p.cursor+1)
				} else {
					p.cursor = max(0, p.cursor-1)
				}
				return nil
			}
		}
	}
	if !p.editingArg && !key.Paste {
		if p.step == contractorFormat || p.step == contractorArguments || p.step == contractorApprovalMode || p.step == contractorApprovalView {
			limit := len(contractorPresets) - 1
			switch p.step {
			case contractorArguments:
				limit = len(p.draft.Arguments) + 1
			case contractorApprovalMode:
				limit = len(contractorApprovalModes) - 1
			case contractorApprovalView:
				limit = len(contractorApprovalViews) - 1
			}
			switch key.String() {
			case "up", "k":
				p.cursor = max(0, p.cursor-1)
			case "down", "j":
				p.cursor = min(limit, p.cursor+1)
			case "delete", "d":
				if p.step == contractorArguments && p.cursor < len(p.draft.Arguments) {
					p.draft.Arguments = slices.Delete(p.draft.Arguments, p.cursor, p.cursor+1)
				}
			}
			return nil
		}
	}
	if p.editingArg || p.step == contractorExecutable || p.step == contractorFolder || p.step == contractorTimeout ||
		p.step == contractorExitCode || p.step == contractorAllowReply || p.step == contractorDenyReply || p.step == contractorName && p.original == "" {
		p.err = ""
		var cmd tea.Cmd
		p.input, cmd = p.input.Update(key)
		return cmd
	}
	return nil
}

func (m *Model) advanceContractor(p *contractorPanel) tea.Cmd {
	value := p.input.Value()
	switch p.step {
	case contractorFormat:
		preset := contractorPresets[p.cursor]
		if p.draft.Format != preset.Format {
			p.draft.Executable, p.draft.Arguments = preset.Executable, slices.Clone(preset.Arguments)
		}
		if p.draft.Format == "" {
			switch preset.Executable {
			case "codex", "claude", "hermes":
				p.draft.Name = preset.Executable
			}
		}
		p.draft.Format = preset.Format
		if !p.draft.SupportsLiteralApproval() {
			p.draft.ApprovalReply, p.draft.DenialReply = "", ""
		}
	case contractorName:
		if p.original != "" {
			break
		}
		candidate := contractor.Profile{Name: strings.TrimSpace(value), Executable: "test", Format: "text"}
		if err := candidate.Validate(); err != nil {
			p.err = uiText("contractor_name_invalid")
			return nil
		}
		if _, ok := config.Contractor(candidate.ToolName()); ok {
			p.err = uiText("contractor_name_taken")
			return nil
		}
		p.draft.Name = candidate.Name
	case contractorExecutable:
		if strings.TrimSpace(value) == "" {
			p.err = uiText("contractor_executable_required")
			return nil
		}
		p.draft.Executable = strings.TrimSpace(value)
	case contractorArguments:
		args := p.draft.Arguments
		if p.editingArg {
			if p.argEdit == len(args) {
				p.draft.Arguments = append(args, value)
			} else {
				args[p.argEdit] = value
			}
			p.cursor = p.argEdit + 1
			p.editingArg = false
			p.input.Blur()
			return nil
		}
		if p.cursor <= len(args) {
			p.argEdit, p.editingArg = p.cursor, true
			p.input.Reset()
			if p.cursor < len(args) {
				p.input.SetValue(args[p.cursor])
				p.input.CursorEnd()
			}
			return p.input.Focus()
		}
	case contractorFolder:
		p.draft.Folder = strings.TrimSpace(value)
	case contractorTimeout, contractorExitCode:
		number := 0
		if value != "" {
			var err error
			number, err = strconv.Atoi(strings.TrimSpace(value))
			limit := 86400
			if p.step == contractorExitCode {
				limit = 255
			}
			if err != nil || number < 0 || number > limit {
				p.err = fmt.Sprintf(uiText("contractor_number_range"), limit)
				return nil
			}
		}
		if p.step == contractorTimeout {
			p.draft.TimeoutSeconds = number
		} else {
			p.draft.PermissionExitCode = number
		}
	case contractorApprovalMode:
		p.draft.ApprovalMode = contractorApprovalModes[p.cursor]
	case contractorApprovalView:
		p.draft.ApprovalView = contractorApprovalViews[p.cursor]
	case contractorAllowReply:
		p.draft.ApprovalReply = value
	case contractorDenyReply:
		p.draft.DenialReply = value
	case contractorReview:
		if err := p.draft.Validate(); err != nil {
			p.err = err.Error()
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		p.cancel, p.err, p.cancelled = cancel, "", false
		profile, home := *p.draft, p.home
		return func() tea.Msg {
			defer cancel()
			return contractorTestResult{p, probeContractor(ctx, profile, home)}
		}
	}
	return p.move(p.step + 1)
}

func probeContractor(ctx context.Context, profile contractor.Profile, home string) error {
	return contractor.TestProfile(ctx, profile, home)
}

func (m *Model) finishContractorTest(result contractorTestResult) tea.Cmd {
	p := result.panel
	if m.contractorPanel != p || p.draft == nil {
		return nil
	}
	p.cancel = nil
	if p.cancelled {
		p.err = uiText("contractor_probe_cancelled")
		return nil
	}
	if result.err != nil {
		detail := m.orch.Keystore.RedactManagedText(m.orch.Paths.TeamDir(), cleanMCPText(result.err.Error()))
		p.err = fmt.Sprintf(uiText("contractor_probe_failed"), TruncateANSI(detail, max(30, min(160, m.width*2-12)), "…"))
		return nil
	}
	settings := config.LoadGlobalSettings()
	index := slices.IndexFunc(settings.Contractors, func(profile contractor.Profile) bool { return profile.Name == p.draft.Name })
	if (p.original == "" && index >= 0) || (p.original != "" && (index < 0 || settings.Contractors[index].Fingerprint("") != p.original)) {
		p.err = uiText("contractor_profile_changed")
		return nil
	}
	if index < 0 {
		settings.Contractors = append(settings.Contractors, *p.draft)
	} else {
		settings.Contractors[index] = *p.draft
	}
	if err := config.SaveGlobalSettings(settings); err != nil {
		p.err = fmt.Sprintf(uiText("contractor_settings_save_failed"), err)
		return nil
	}
	name := p.draft.Name
	p.profiles, p.draft, p.original = config.ConfiguredContractors(), nil, ""
	p.listCursor = contractorProfileRow + slices.IndexFunc(p.profiles, func(profile contractor.Profile) bool { return profile.Name == name })
	return m.showToast(toastSuccess, uiText("contractor_probe_saved"))
}

func (p *contractorPanel) reviewRows() []string {
	rows := []string{p.draft.Name + " · " + p.draft.Format, p.draft.Executable}
	for _, arg := range p.draft.Arguments {
		rows = append(rows, strconv.Quote(arg))
	}
	if p.draft.ApprovalReply != "" || p.draft.DenialReply != "" {
		rows = append(rows, uiText("contractor_field_allow_reply")+" · "+strconv.Quote(p.draft.ApprovalReply),
			uiText("contractor_field_deny_reply")+" · "+strconv.Quote(p.draft.DenialReply))
	}
	folder := p.draft.Folder
	if folder == "" {
		folder = p.home
	}
	return append(rows, uiText("contractor_field_folder")+" · "+folder, fmt.Sprintf(uiText("contractor_review_limits"), p.draft.TimeoutSeconds, p.draft.PermissionExitCode),
		uiText("contractor_approval_mode_"+p.draft.EffectiveApprovalMode()), uiText("contractor_approval_view_"+p.draft.EffectiveApprovalView()))
}

func (m *Model) deleteContractor(panel *contractorPanel, profile contractor.Profile) tea.Cmd {
	err := config.DeleteContractor(profile.Name, profile.Fingerprint(""))
	panel.profiles = config.ConfiguredContractors()
	panel.listCursor = min(panel.listCursor, panel.lastListRow())
	switch {
	case errors.Is(err, config.ErrContractorProfileChanged):
		panel.err = uiText("contractor_profile_changed")
	case err != nil:
		panel.err = fmt.Sprintf(uiText("contractor_settings_save_failed"), err)
	default:
		return m.showToast(toastSuccess, fmt.Sprintf(uiText("contractor_deleted"), profile.Name))
	}
	return nil
}

func (m *Model) renderContractors(w, h int) string {
	p := m.contractorPanel
	if profile := p.deleteProfile; profile != nil {
		detail := fmt.Sprintf(uiText("contractor_delete_question"), profile.Name)
		return m.renderOverlayModal(uiText("contractors_heading"), detail,
			[]string{uiText("contractor_delete_cancel"), uiText("contractor_delete_action")},
			p.deleteCursor, uiText("contractor_delete_controls"), w, h)
	}
	var rows []string
	detail, footer, cursor := p.err, uiText("contractor_manager_controls"), p.listCursor
	if p.draft == nil {
		if !p.deletePicker {
			rows = append(rows, uiText("contractor_add"))
			if len(p.profiles) > 0 {
				rows = append(rows, uiText("contractor_delete_action"))
			}
		}
		for _, profile := range p.profiles {
			rows = append(rows, contractorIdentity(profile.Name, profile.Harness())+" · "+profile.Executable)
		}
		if p.deletePicker {
			return m.renderOverlayModal(uiText("contractor_delete_action"), uiText("contractor_delete_pick"), rows,
				p.deleteIndex, uiText("contractor_format_controls"), w, h)
		}
		return m.renderOverlayModal(uiText("contractors_heading"), detail, rows, cursor, footer, w, h)
	}
	title := fmt.Sprintf(uiText("contractor_step"), p.step+1, contractorReview+1, uiText(contractorLabels[p.step]))
	p.input.Width = max(1, w-12)
	footer, cursor = uiText("contractor_step_controls"), 0
	switch {
	case p.cancel != nil:
		rows = []string{uiText("contractor_probe_running")}
		footer = uiText("contractor_probe_cancel")
	case p.editingArg:
		rows = []string{p.input.View()}
		if detail == "" {
			detail = uiText("contractor_argument_help")
		}
		footer = uiText("contractor_argument_entry_controls")
	case p.step == contractorFormat:
		for _, preset := range contractorPresets {
			rows = append(rows, uiText(preset.Label))
		}
		cursor = p.cursor
		footer = uiText("contractor_format_controls")
	case p.step == contractorApprovalMode || p.step == contractorApprovalView:
		options, prefix := contractorApprovalModes, "contractor_approval_mode_"
		if p.step == contractorApprovalView {
			options, prefix = contractorApprovalViews, "contractor_approval_view_"
		}
		for _, option := range options {
			rows = append(rows, uiText(prefix+option))
		}
		cursor = p.cursor
		footer = uiText("contractor_format_controls")
	case p.step == contractorArguments:
		for _, arg := range p.draft.Arguments {
			rows = append(rows, strconv.Quote(arg))
		}
		rows = append(rows, uiText("contractor_argument_add"), uiText("contractor_continue"))
		cursor = p.cursor
		footer = uiText("contractor_arguments_controls")
	case p.step == contractorName && p.original != "":
		rows = []string{p.draft.Name}
	case p.step == contractorReview:
		rows, cursor = p.reviewRows(), p.cursor
		footer = uiText("contractor_review_controls")
	default:
		rows = []string{p.input.View()}
		if detail == "" {
			switch p.step {
			case contractorFolder:
				detail = uiText("contractor_folder_help")
			case contractorTimeout:
				detail = uiText("contractor_timeout_help")
			case contractorExitCode:
				detail = uiText("contractor_exit_help")
			case contractorAllowReply, contractorDenyReply:
				detail = uiText("contractor_custom_reply_help")
			case contractorExecutable:
				if p.draft.Format == "claude-sdk" {
					detail = uiText("contractor_sdk_help")
				}
			}
		}
	}
	return m.renderOverlayModal(title, detail, rows, cursor, footer, w, h)
}
