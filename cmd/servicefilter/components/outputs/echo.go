package outputs

import (
	"github.com/servicefilter/servicefilter-go/internal/components/outputs/echo"
	outputsLoader "github.com/servicefilter/servicefilter-go/pkg/components/outputs"
)

func init() {

	outputsLoader.DefaultRegistry.RegisterOutput(func() outputsLoader.ServicefilterOutput {
		return echo.NewEcho()
	}, "echo")
}
