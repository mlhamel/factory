package config

type DieError struct {
	Msg string
}

func (d DieError) Error() string {
	return d.Msg
}
