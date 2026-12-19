package job

type State string

const Queued State = "queued"

type Job struct{ State State }

func Start(State) {}
