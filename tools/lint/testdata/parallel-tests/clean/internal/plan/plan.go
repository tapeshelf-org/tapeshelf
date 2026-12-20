package plan

type Planner struct{}

func (Planner) Parallel()                     {}
func (Planner) Run(_ string, f func(Planner)) { f(Planner{}) }
