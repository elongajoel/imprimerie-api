// Package money regroupe les conversions monétaires entières entre USD (centimes)
// et CDF (francs). Aucun float n'est utilisé : toutes les opérations sont en int64.
package money

// CDFToUSDCentsCeil convertit un montant CDF en centimes USD, arrondi au centime
// supérieur. Ce choix surestime légèrement la dette : il est utilisé pour les
// contrôles de plafond de crédit (jamais sous-estimer une dette).
func CDFToUSDCentsCeil(cdfAmount, cdfPerUSD int64) int64 {
	if cdfAmount <= 0 || cdfPerUSD <= 0 {
		return 0
	}
	return (cdfAmount*100 + cdfPerUSD - 1) / cdfPerUSD
}

// CDFToUSDCentsFloor convertit un montant CDF en centimes USD, arrondi au centime
// inférieur. Utilisé lorsqu'un montant de paiement/avance est consommé.
func CDFToUSDCentsFloor(cdfAmount, cdfPerUSD int64) int64 {
	if cdfAmount <= 0 || cdfPerUSD <= 0 {
		return 0
	}
	return cdfAmount * 100 / cdfPerUSD
}

// USDCentsToCDFFloor convertit des centimes USD en CDF, arrondi au franc inférieur.
func USDCentsToCDFFloor(usdCents, cdfPerUSD int64) int64 {
	if usdCents <= 0 || cdfPerUSD <= 0 {
		return 0
	}
	return usdCents * cdfPerUSD / 100
}

// USDCentsToCDFCeil convertit des centimes USD en CDF, arrondi au franc supérieur.
func USDCentsToCDFCeil(usdCents, cdfPerUSD int64) int64 {
	if usdCents <= 0 || cdfPerUSD <= 0 {
		return 0
	}
	return (usdCents*cdfPerUSD + 99) / 100
}
