package subscriptions

import (
	"net/http"

	"github.com/Transmogriffy-Global-Private-Limited/ev-cms-backend-new/src/auth"
	"github.com/gin-gonic/gin"
)

// Registered under the preexisting authenticated Platform-only route group.
func (handler *Handler) getPlanCowAddons(ctx *gin.Context) {
	principal, _ := auth.CurrentPrincipal(ctx)
	planID, ok := parseID(ctx, "plan_id", "invalid_plan_id")
	if !ok {
		return
	}
	view, err := handler.service.GetPlanCowAddons(ctx.Request.Context(), principal, planID)
	write(ctx, http.StatusOK, view, err)
}

func (handler *Handler) setDraftCowOffering(ctx *gin.Context) {
	principal, _ := auth.CurrentPrincipal(ctx)
	planID, ok := parseID(ctx, "plan_id", "invalid_plan_id")
	if !ok {
		return
	}
	var request CowAddonChange
	if !decode(ctx, &request) {
		return
	}
	view, err := handler.service.SetDraftCowOffering(ctx.Request.Context(), principal, planID, request)
	write(ctx, http.StatusOK, view, err)
}

func (handler *Handler) getSubscriptionCowAddon(ctx *gin.Context) {
	principal, cpoID, ok := principalAndCPO(ctx)
	if !ok {
		return
	}
	view, err := handler.service.GetSubscriptionCowAddon(ctx.Request.Context(), principal, cpoID)
	write(ctx, http.StatusOK, view, err)
}

func (handler *Handler) setSubscriptionCowProposal(ctx *gin.Context) {
	principal, cpoID, ok := principalAndCPO(ctx)
	if !ok {
		return
	}
	var request CowAddonChange
	if !decode(ctx, &request) {
		return
	}
	view, err := handler.service.SetSubscriptionCowProposal(ctx.Request.Context(), principal, cpoID, request)
	write(ctx, http.StatusOK, view, err)
}
