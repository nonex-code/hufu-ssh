package xfer

// conflictPlan is the answer to "the target is already there": the flag, an
// earlier "all" answer from the human, or the human now. Both directions of
// transfer go through it, so they cannot drift apart.
type conflictPlan struct {
	mode conflictMode
	all  Choice // set once the human answered with an all-scope choice
}

// decide reports what to do with one existing target. exists=false is a free
// target: nothing to ask. ask is only called when the human has to answer.
func (p *conflictPlan) decide(exists bool, ask func() (Choice, error)) (conflictAction, error) {
	if !exists {
		return actOverwrite, nil
	}
	switch p.all {
	case ChoiceOverwrite:
		return actOverwrite, nil
	case ChoiceSkip:
		return actSkip, nil
	case ChoiceRename:
		return actRename, nil
	}
	switch p.mode {
	case modeForce:
		return actOverwrite, nil
	case modeSkip:
		return actSkip, nil
	case modeRename:
		return actRename, nil
	}
	ch, err := ask()
	if err != nil {
		if err == ErrCanceled {
			return actSkip, ErrCanceled
		}
		return actSkip, err
	}
	switch ch {
	case ChoiceOverwrite:
		return actOverwrite, nil
	case ChoiceSkip:
		return actSkip, nil
	case ChoiceRename:
		return actRename, nil
	case ChoiceOverwriteAll:
		p.all = ChoiceOverwrite
		return actOverwrite, nil
	case ChoiceSkipAll:
		p.all = ChoiceSkip
		return actSkip, nil
	case ChoiceRenameAll:
		p.all = ChoiceRename
		return actRename, nil
	}
	return actSkip, ErrCanceled
}
