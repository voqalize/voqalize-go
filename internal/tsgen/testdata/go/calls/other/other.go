// Package other declares an action the calls package dispatches.
package other

const ShowTableName = "show_table"

type ShowTable struct {
	N int `json:"n"`
}

func (*ShowTable) ActionName() string { return ShowTableName }
