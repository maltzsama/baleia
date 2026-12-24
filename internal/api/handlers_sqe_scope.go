package api

import "context"

// sqeScopeKeysCache is short so that a rotated key spreads quickly.
const sqeScopeKeysCache = "public, max-age=300"

// GetSQEScopeKeys — GET /sqe/scope/jwks.json. Public: SQE, which has no Baleia
// account, fetches it to verify the signed catalog scope (ADR 0032).
func (h *CatalogHandlers) GetSQEScopeKeys(context.Context, GetSQEScopeKeysRequestObject) (GetSQEScopeKeysResponseObject, error) {
	var set SQEScopeKeySet
	for _, k := range h.sqeScopeKeys.Public() {
		set.Keys = append(set.Keys, SQEScopeKey{
			Kty: SQEScopeKeyKty(k.Kty), Crv: SQEScopeKeyCrv(k.Crv), X: k.X, Y: k.Y,
			Kid: k.Kid, Alg: SQEScopeKeyAlg(k.Alg), Use: SQEScopeKeyUse(k.Use),
		})
	}
	if set.Keys == nil {
		return GetSQEScopeKeys404JSONResponse{NotFoundJSONResponse: NotFoundJSONResponse{Code: ErrorCodeNotFound, Message: "no SQE scope key is configured"}}, nil
	}
	return GetSQEScopeKeys200JSONResponse{Body: set, Headers: GetSQEScopeKeys200ResponseHeaders{CacheControl: sqeScopeKeysCache}}, nil
}
