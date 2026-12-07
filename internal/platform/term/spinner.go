package term

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type Spinner struct {
	Frames []string
	Label  string
	frame  int
}

type spinnerTickMsg struct{}

func (s Spinner) Init() tea.Cmd {
	return s.tick()
}

type SpinnerTickMsg = spinnerTickMsg

func (s Spinner) Update(msg tea.Msg) (Spinner, tea.Cmd) {
	if _, ok := msg.(spinnerTickMsg); !ok {
		return s, nil
	}
	frames := s.Frames
	if len(frames) == 0 {
		frames = SpinnerFrames
	}
	s.frame = (s.frame + 1) % len(frames)
	return s, s.tick()
}

func (s Spinner) View() string {
	frames := s.Frames
	if len(frames) == 0 {
		frames = SpinnerFrames
	}
	return Brandc(frames[s.frame%len(frames)]) + " " + Dimc(s.Label)
}

func (s Spinner) tick() tea.Cmd {
	return tea.Tick(80*time.Millisecond, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}
