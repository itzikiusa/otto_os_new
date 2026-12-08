package skillmodel

import "otto/internal/serdejson"

var skillEvalStatusVariants = []string{string(EvalRunning), string(EvalDone), string(EvalError), string(EvalCancelled)}

func (s *SkillEvalStatus) UnmarshalJSON(raw []byte) error {
	name, err := serdejson.ParseEnum(raw, skillEvalStatusVariants)
	if err != nil {
		return err
	}
	*s = SkillEvalStatus(name)
	return nil
}
