package tui

import "testing"

func TestFirstRunOnboardingOffersAllProviderPaths(t *testing.T) {
	want := []OnboardingOption{OptionCustom, OptionCommandCode, OptionCodex, OptionOpenCodeFree}
	if len(onboardingCards) != len(want) {
		t.Fatalf("onboardingCards tiene %d opciones, se esperaban %d", len(onboardingCards), len(want))
	}
	for i, option := range want {
		if onboardingCards[i].option != option {
			t.Fatalf("opción %d = %v, se esperaba %v", i, onboardingCards[i].option, option)
		}
	}
	if onboardingCards[1].title != "Command Code" {
		t.Fatalf("título Command Code = %q", onboardingCards[1].title)
	}
	if onboardingCards[3].title != "Continuar con OpenCode Free" {
		t.Fatalf("título gratuito = %q", onboardingCards[3].title)
	}
}
