package config

import "testing"

func TestResolverOptions(t *testing.T) {
	var defaults Options
	defaults.Defaults()
	if defaults.CacheCapacity != 16384 || defaults.AttemptMS != 2000 || defaults.BudgetMS != 4000 {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}
	custom := Options{StaleTTL: 30, QueryLog: true, DisablePrefetch: true, CacheCapacity: 32, AttemptMS: 100, BudgetMS: 500}
	got := custom
	got.Defaults()
	if got != custom || got.Validate() != nil {
		t.Fatalf("invalid custom settings: %+v", got)
	}
	for _, update := range []func(*Options){
		func(o *Options) { o.StaleTTL = -1 },
		func(o *Options) { o.StaleTTL = 86401 },
		func(o *Options) { o.CacheCapacity = 0 },
		func(o *Options) { o.CacheCapacity = 1000001 },
		func(o *Options) { o.AttemptMS = 0 },
		func(o *Options) { o.BudgetMS = 99 },
		func(o *Options) { o.BudgetMS = 60001 },
	} {
		opts := custom
		update(&opts)
		if opts.Validate() == nil {
			t.Errorf("accepted invalid settings: %+v", opts)
		}
	}
}

func TestResolverAddresses(t *testing.T) {
	for _, addr := range []string{"999.999.999.999:53", "localhost:0", ":53"} {
		if ValidateEndpoint(addr, "udp", false) == nil {
			t.Errorf("accepted invalid forwarder %q", addr)
		}
	}
	if ValidateHost("test.example", "bad") == nil {
		t.Error("accepted invalid address for A record")
	}
}
