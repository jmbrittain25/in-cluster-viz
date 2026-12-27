package world

// phase is a State.Phase in one byte. types.go says what each means.
type phase uint8

const (
	parked phase = iota
	driving
	stopped
	offRoad
	halted
	setup
	taxi
	pushback
	takeoff
	climb
	cruise
	descent
	approach
	landing
	hover
	training
	loiter
	berthed
	manoeuvring
	anchored
	underway
	fishing
	patrol
	drifting
	ramp
	swimming
	moored
	away
)

var phaseNames = [...]string{"parked", "driving", "stopped", "off_road", "halted", "setup", "taxi", "pushback", "takeoff", "climb", "cruise", "descent",
	"approach", "landing", "hover", "training", "loiter", "berthed", "manoeuvring", "anchored", "underway", "fishing", "patrol", "drifting", "ramp", "swimming", "moored", "away"}
