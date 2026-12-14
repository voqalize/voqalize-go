package other

// From elsewhere.
type Ping struct {
	N int `json:"n"`
}

func (Ping) JSONSchemaDescription() string { return "From elsewhere." }

type Pos struct {
	X int `json:"x"`
}
