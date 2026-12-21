package coral_test

import (
	"fmt"
	"time"

	"github.com/zhengkai/coral/v3"
)

func ExampleNew() {
	var stats coral.Stats
	users := coral.New(func(id int) (string, error) {
		return fmt.Sprintf("user-%d", id), nil
	}, coral.WithStats(&stats), coral.WithTTL(time.Minute))
	fmt.Println(users.Get(42))
	fmt.Println(users.Get(42))
	fmt.Println(stats.Snapshot().Hits)
	// Output:
	// user-42 <nil>
	// user-42 <nil>
	// 1
}

func ExampleNewFunc() {
	c := coral.NewFunc[string, string](coral.WithCLOCK(10000))
	for _, source := range []string{"primary", "replica"} {
		v, err := c.Get("name", func() (string, error) {
			return "from " + source, nil
		})
		fmt.Println(v, err)
	}
	// Output:
	// from primary <nil>
	// from primary <nil>
}
