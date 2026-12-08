package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Images handles OpenAI Images API requests.
// POST /v1/images/generations
// POST /v1/images/edits
func (h *OpenAIGatewayHandler) Images(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	requestStart := time.Now()

	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return
	}

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return
	}
	reqLog := requestLogger(
		c,
		"handler.openai_gateway.images",
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return
	}

	body, err := pkghttputil.ReadRequestBodyWithPrealloc(c.Request)
	if err != nil {
		if handleRequestBodyReadError(c, reqLog, err) {
			return
		}
		status, message := requestBodyReadFailure(reqLog, c.Request, err)
		h.errorResponse(c, status, "invalid_request_error", message)
		return
	}
	if len(body) == 0 {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Request body is empty")
		return
	}

	if isMultipartImagesContentType(c.GetHeader("Content-Type")) {
		setOpsRequestContext(c, "", false)
	} else {
		setOpsRequestContext(c, "", false)
	}

	parsed, err := h.gatewayService.ParseOpenAIImagesRequest(c, body)
	if err != nil {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	requestModel := parsed.Model
	h.prepareStudioImages(c, parsed, body)
	apiKey, err = h.gatewayService.RefreshImageQualityKey(c.Request.Context(), apiKey, requestModel)
	if err != nil {
		h.errorResponse(c, http.StatusServiceUnavailable, "pricing_unavailable", err.Error())
		return
	}
	// Keep downstream adapters on the same fresh enrollment decision.
	c.Set(string(middleware2.ContextKeyAPIKey), apiKey)
	ensureCompositeTargetPlatform(c, apiKey, requestModel)
	clientRequestModel := clientRequestedModel(c, requestModel)
	routingModel := requestModel
	if resolvedModel, ok := service.ResolvedUpstreamModelFromContext(c.Request.Context()); ok {
		routingModel = resolvedModel
	}
	if !compositeTargetPlatformAllowed(c, apiKey, requestModel, service.PlatformOpenAI) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Model is not supported by this OpenAI-compatible endpoint for composite groups")
		return
	}

	reqLog = reqLog.With(
		zap.String("model", clientRequestModel),
		zap.String("routing_model", routingModel),
		zap.Bool("stream", parsed.Stream),
		zap.Bool("multipart", parsed.Multipart),
		zap.String("capability", string(parsed.RequiredCapability)),
		zap.String("img_quality", parsed.Quality),
		zap.String("img_size", parsed.Size),
	)

	if !service.GroupAllowsImageGeneration(apiKey.Group) {
		h.errorResponse(c, http.StatusForbidden, "permission_error", service.ImageGenerationPermissionMessage())
		return
	}
	if apiKey.Group.ModelAllowlistEnabled() && !apiKey.Group.ModelAllowlist.Allows(requestModel) {
		h.errorResponse(c, http.StatusNotFound, "model_not_found", "Model is not available for this group")
		return
	}
	var imagePricing *service.ImageQualityPriceSnapshot
	enrolled, pricingErr := h.gatewayService.ImageQualityPricingEnrolled(apiKey, requestModel)
	if pricingErr != nil {
		h.errorResponse(c, http.StatusBadRequest, "pricing_not_configured", pricingErr.Error())
		return
	}
	if enrolled || c.GetHeader("X-Image-Quote") != "" {
		index, err := strconv.Atoi(c.GetHeader("X-Image-Quote-Index"))
		if err != nil || !h.gatewayService.ImageQualitySettlementReady() {
			h.errorResponse(c, http.StatusServiceUnavailable, "pricing_unavailable", "Quoted image settlement is unavailable")
			return
		}
		imagePricing, err = h.gatewayService.AcceptImageQualityQuote(c.Request.Context(), apiKey, parsed, c.GetHeader("X-Image-Quote"), index, time.Now())
		if err != nil {
			h.errorResponse(c, http.StatusConflict, "image_quote_refresh_required", err.Error())
			return
		}
		c.Request = c.Request.WithContext(service.WithImageQualityPricing(c.Request.Context(), imagePricing))
	}
	if decision := h.checkSecurityAudit(c, reqLog, apiKey, subject, service.ContentModerationProtocolOpenAIImages, requestModel, parsed.ModerationBody()); decision != nil && !decision.AllowNextStage {
		h.openAISecurityAuditError(c, decision)
		return
	}
	imageReleaseFunc, acquired := h.acquireImageGenerationSlot(c, streamStarted)
	if !acquired {
		return
	}
	if imageReleaseFunc != nil {
		defer imageReleaseFunc()
	}

	setOpsRequestContext(c, clientRequestModel, parsed.Stream)
	setOpsEndpointContext(c, "", int16(service.RequestTypeFromLegacy(parsed.Stream, false)))

	channelMapping, _ := h.gatewayService.ResolveChannelMappingAndRestrict(c.Request.Context(), apiKey.GroupID, routingModel)

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}

	subscription, _ := middleware2.GetSubscriptionFromContext(c)

	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())
	routingStart := time.Now()

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, parsed.Stream, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.QuotaPlatform(c.Request.Context(), apiKey)); err != nil {
		reqLog.Info("openai.images.billing_eligibility_check_failed", zap.Error(err))
		if imagePricing != nil && errors.Is(err, service.ErrInsufficientBalance) {
			h.errorResponse(c, http.StatusForbidden, "insufficient_balance", "Insufficient balance; no supplier request was made")
			return
		}
		status, code, message, retryAfter := billingErrorDetails(err)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}

	// 余额模式在途预留（与计费同口径估算；计费任务扣减余额缓存后才释放）。
	inflightDone := inflightNoop
	var inflightErr error
	if imagePricing != nil {
		var reservation *service.InflightReservation
		reservation, inflightErr = h.billingCacheService.ReserveQuotedImageCharge(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, imagePricing.Amount())
		if inflightErr == nil {
			c.Request = c.Request.WithContext(service.WithInflightReservation(c.Request.Context(), reservation))
			inflightDone = reservation.HandlerDone
		}
	} else {
		inflightDone, inflightErr = reserveInflightBalance(c, h.billingCacheService, h.gatewayService, apiKey, subscription, service.InflightEstimateRequest{Model: routingModel, BodyBytes: len(body), Kind: service.InflightEstimateImage, Units: parsed.N})
	}
	if inflightErr != nil {
		if imagePricing != nil && errors.Is(inflightErr, service.ErrInsufficientBalance) {
			h.errorResponse(c, http.StatusForbidden, "insufficient_balance", "Insufficient balance for the quoted image; no supplier request was made")
			return
		}
		status, code, message, retryAfter := billingErrorDetails(inflightErr)
		if retryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(retryAfter))
		}
		h.handleStreamingAwareError(c, status, code, message, streamStarted)
		return
	}
	defer inflightDone()

	sessionHash := h.gatewayService.GenerateExplicitSessionHash(c, body)
	requestCtx := service.WithOpenAIImageSizeRouting(service.WithOpenAIImagesEndpoint(service.WithOpenAIImageGenerationIntent(c.Request.Context())), parsed.Size)

	maxAccountSwitches := h.maxAccountSwitches
	switchCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	var lastFailoverErr *service.UpstreamFailoverError
	stopJSONKeepalive := func() {}
	jsonKeepaliveStarted := false
	defer func() { stopJSONKeepalive() }()
	var oauth429FailoverState service.OpenAIOAuth429FailoverState
	var imageClaimID int64

	for {
		reqLog.Debug("openai.images.account_selecting", zap.Int("excluded_account_count", len(failedAccountIDs)))
		selection, scheduleDecision, err := h.gatewayService.SelectAccountWithSchedulerForImages(
			requestCtx,
			apiKey.GroupID,
			sessionHash,
			routingModel,
			failedAccountIDs,
			parsed.RequiredCapabilityForModel(channelMapping.MappedModel),
		)
		if err != nil {
			if failoverClientGone(c) {
				reqLog.Info("openai.images.account_select_aborted_client_disconnected", zap.Error(err))
				return
			}
			reqLog.Warn("openai.images.account_select_failed",
				zap.Error(err),
				zap.Int("excluded_account_count", len(failedAccountIDs)),
			)
			if len(failedAccountIDs) == 0 {
				if tier, unsupported := h.gatewayService.OpenAIImageSizeTierUnsupported(c.Request.Context(), apiKey.GroupID, routingModel, parsed.Size, "", parsed.RequiredCapabilityForModel(channelMapping.MappedModel)); unsupported {
					service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
					h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", service.OpenAIImageSizeTierUnsupportedMessage(parsed.Size, tier), streamStarted)
					return
				}
				cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, clientRequestModel, routingModel, service.PlatformOpenAI)
				if !cls.ModelNotFound {
					markOpsRoutingCapacityLimitedIfNoAvailable(c, err)
				}
				message := cls.Message
				if !cls.ModelNotFound {
					message = "No available compatible accounts"
				}
				h.handleStreamingAwareError(c, cls.Status, cls.ErrType, message, streamStarted)
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, streamStarted)
			} else {
				h.handleFailoverExhaustedSimple(c, 502, streamStarted)
			}
			return
		}
		if selection == nil || selection.Account == nil {
			cls := classifyNoAccountErrorFromGin(c, h.gatewayService, apiKey, clientRequestModel, routingModel, service.PlatformOpenAI)
			if !cls.ModelNotFound {
				markOpsRoutingCapacityLimited(c)
			}
			message := cls.Message
			if !cls.ModelNotFound {
				message = "No available compatible accounts"
			}
			h.handleStreamingAwareError(c, cls.Status, cls.ErrType, message, streamStarted)
			return
		}

		reqLog.Debug("openai.images.account_schedule_decision",
			zap.String("layer", scheduleDecision.Layer),
			zap.Bool("sticky_session_hit", scheduleDecision.StickySessionHit),
			zap.Int("candidate_count", scheduleDecision.CandidateCount),
			zap.Int("top_k", scheduleDecision.TopK),
			zap.Int64("latency_ms", scheduleDecision.LatencyMs),
			zap.Float64("load_skew", scheduleDecision.LoadSkew),
		)

		account := selection.Account
		admissionModel := account.GetMappedModel(firstNonEmptyString(channelMapping.MappedModel, routingModel))
		if err := h.gatewayService.ValidateAtlasCloudImagePricing(requestCtx, apiKey, parsed, admissionModel); err != nil {
			if selection.Acquired && selection.ReleaseFunc != nil {
				selection.ReleaseFunc()
			}
			h.errorResponse(c, http.StatusBadRequest, "pricing_not_configured", err.Error())
			return
		}
		if rejectSelectedAccountIfModerated(c, account.ID, selectionReleaseFunc(selection), h.openAISecurityAuditError) {
			return
		}
		sessionHash = ensureOpenAIPoolModeSessionHash(sessionHash, account)
		reqLog.Debug("openai.images.account_selected", zap.Int64("account_id", account.ID), zap.String("account_name", account.Name))
		setOpsSelectedAccount(c, account.ID, account.Platform)

		accountReleaseFunc, slotResult := h.acquireResponsesAccountSlot(c, apiKey.GroupID, sessionHash, selection, parsed.Stream, &streamStarted, reqLog)
		if slotResult == openAISlotAcquireProfitVetoed {
			// Images 调度不装利润门，此分支实际不可达；防御性排除重选并受同一否决上限约束。
			if !recordOpenAIProfitVeto(failedAccountIDs, account.ID, &profitVetoCount) {
				h.handleOpenAIProfitVetoExhausted(c, streamStarted, reqLog, profitVetoCount)
				return
			}
			continue
		}
		if slotResult != openAISlotAcquireOK {
			return
		}

		service.SetOpsLatencyMs(c, service.OpsRoutingLatencyMsKey, time.Since(routingStart).Milliseconds())
		if imagePricing != nil {
			claimID, err := imagePricing.Claim(requestCtx, service.HashUsageRequestPayload(body))
			if err != nil {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
				if errors.Is(err, service.ErrIdempotencyStoreUnavail) {
					h.errorResponse(c, http.StatusServiceUnavailable, "image_claim_unavailable", "Image submission storage is unavailable; no supplier request was made")
				} else {
					h.errorResponse(c, http.StatusConflict, "image_quote_already_submitted", "This quoted image cannot be resubmitted; check the existing result before creating a new request")
				}
				return
			}
			imageClaimID = claimID
		}
		// A previous non-Atlas account attempt must not commit keepalive headers
		// before failover to a priced AtlasCloud image account.
		atlasCloudImage := service.IsAtlasCloudPricedImageModel(parsed.Model) ||
			service.IsAtlasCloudPricedImageModel(channelMapping.MappedModel) ||
			(account.SupportsOpenAIEndpointCapability(service.OpenAIEndpointCapabilityAtlasCloudVideo) &&
				service.IsAtlasCloudPricedImageModel(admissionModel))
		if !parsed.Stream && !jsonKeepaliveStarted && !atlasCloudImage {
			stopJSONKeepalive = service.StartOpenAIImagesJSONKeepalive(c, h.openAIImagesJSONKeepaliveInterval())
			jsonKeepaliveStarted = true
		}
		forwardStart := time.Now()
		writerSizeBeforeForward := service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c)
		result, err := func() (*service.OpenAIForwardResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardImages(requestCtx, c, account, body, parsed, channelMapping.MappedModel)
		}()
		forwardDurationMs := time.Since(forwardStart).Milliseconds()
		upstreamLatencyMs, _ := getContextInt64(c, service.OpsUpstreamLatencyMsKey)
		responseLatencyMs := forwardDurationMs
		if upstreamLatencyMs > 0 && forwardDurationMs > upstreamLatencyMs {
			responseLatencyMs = forwardDurationMs - upstreamLatencyMs
		}
		service.SetOpsLatencyMs(c, service.OpsResponseLatencyMsKey, responseLatencyMs)
		if result != nil && result.FirstTokenMs != nil {
			service.SetOpsLatencyMs(c, service.OpsTimeToFirstTokenMsKey, int64(*result.FirstTokenMs))
		}
		if err != nil {
			if imagePricing != nil && (result == nil || result.ImageCount == 0) {
				// Never fail over a paid, quoted child after its upstream outcome becomes uncertain.
				if auditErr := imagePricing.MarkForwardFailure(requestCtx); auditErr != nil {
					reqLog.Error("openai.images.outcome_persistence_failed", zap.Any("image_outcome", imagePricing.Outcome()), zap.Error(auditErr))
				}
				if !c.Writer.Written() {
					code, message := "image_outcome_unknown", "Generation outcome is uncertain; do not resubmit this image"
					if state := imagePricing.Outcome().Status; state == "failed" || state == "not_submitted" {
						code, message = "image_generation_failed", "Image generation failed; this image was not charged to your balance"
						var imageUpstreamErr *service.OpenAIImagesUpstreamError
						if errors.As(err, &imageUpstreamErr) &&
							imageUpstreamErr.Code == "atlascloud_temporarily_unavailable" {
							code, message = imageUpstreamErr.Code, imageUpstreamErr.Message
						}
					}
					h.imageQualityErrorResponse(c, http.StatusBadGateway, code, message, imagePricing)
				}
				return
			}
			if result != nil && result.ImageCount > 0 {
				reqLog.Warn("openai.images.forward_partial_error_with_image_result",
					zap.Int64("account_id", account.ID),
					zap.Int("image_count", result.ImageCount),
					zap.Error(err),
				)
			} else {
				var imageUpstreamErr *service.OpenAIImagesUpstreamError
				if errors.As(err, &imageUpstreamErr) {
					retryableServerError := service.IsOpenAIImagesRetryableUpstreamError(imageUpstreamErr)
					if retryableServerError {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), false, nil, err)
					} else {
						h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), true, nil)
						h.recordOpenAIImagesSafetyRefusal(c, apiKey, account, clientRequestModel, parsed.Prompt, imageUpstreamErr)
					}
					logEvent := "openai.images.upstream_user_error"
					if retryableServerError {
						logEvent = "openai.images.upstream_server_error_after_flush"
					}
					reqLog.Warn(logEvent,
						zap.Int64("account_id", account.ID),
						zap.Int("status_code", imageUpstreamErr.StatusCode),
						zap.String("error_type", imageUpstreamErr.ErrorType),
						zap.String("error_code", imageUpstreamErr.Code),
						zap.Error(err),
					)
					return
				}
				var failoverErr *service.UpstreamFailoverError
				if errors.As(err, &failoverErr) {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), false, nil, err)
					if service.OpenAIImagesJSONKeepaliveAdjustedWrittenSize(c) != writerSizeBeforeForward {
						reqLog.Warn("openai.images.upstream_failover_skipped_after_flush",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						h.handleFailoverExhausted(c, failoverErr, true)
						return
					}
					if failoverClientGone(c) {
						reqLog.Info("openai.images.failover_aborted_client_disconnected",
							zap.Int64("account_id", account.ID),
							zap.Int("upstream_status", failoverErr.StatusCode),
						)
						return
					}
					if failoverErr.RetryableOnSameAccount {
						retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
						if sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) {
							sameAccountRetryCount[account.ID]++
							retryDelay := sameAccountRetryDelayFor(failoverErr, sameAccountRetryCount[account.ID])
							retryFields := appendUpstreamRetryAfterField([]zap.Field{
								zap.Int64("account_id", account.ID),
								zap.Int("upstream_status", failoverErr.StatusCode),
								zap.Int("retry_limit", sameAccountRetryLogLimit(failoverErr, retryLimit)),
								zap.Int("retry_count", sameAccountRetryCount[account.ID]),
								zap.Duration("retry_delay", retryDelay),
								zap.Duration("retry_budget_remaining", sameAccountRetryBudgetRemaining(failoverErr)),
							}, failoverErr)
							reqLog.Warn("openai.images.pool_mode_same_account_retry", retryFields...)
							select {
							case <-requestCtx.Done():
								return
							case <-time.After(retryDelay):
							}
							continue
						}
					}
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					lastFailoverErr = failoverErr
					if switchCount >= maxAccountSwitches {
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					switchCount++
					if h.gatewayService.ShouldStopOpenAIOAuth429Failover(account, failoverErr.StatusCode, switchCount, &oauth429FailoverState) {
						h.handleFailoverExhausted(c, failoverErr, streamStarted)
						return
					}
					switchFields := appendUpstreamRetryAfterField([]zap.Field{
						zap.Int64("account_id", account.ID),
						zap.Int("upstream_status", failoverErr.StatusCode),
						zap.Int("switch_count", switchCount),
						zap.Int("max_switches", maxAccountSwitches),
					}, failoverErr)
					reqLog.Warn("openai.images.upstream_failover_switching", switchFields...)
					continue
				}
				h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), false, nil, err)
				upstreamErrorAlreadyCommunicated := openAIForwardErrorAlreadyCommunicated(c, writerSizeBeforeForward, err)
				wroteFallback := false
				if !upstreamErrorAlreadyCommunicated {
					wroteFallback = h.ensureForwardErrorResponse(c, streamStarted)
				}
				fields := []zap.Field{
					zap.Int64("account_id", account.ID),
					zap.Bool("fallback_error_response_written", wroteFallback),
					zap.Bool("upstream_error_response_already_written", upstreamErrorAlreadyCommunicated),
					zap.Error(err),
				}
				if shouldLogOpenAIForwardFailureAsWarn(c, wroteFallback) {
					reqLog.Warn("openai.images.forward_failed", fields...)
					return
				}
				reqLog.Error("openai.images.forward_failed", fields...)
				return
			}
		}
		if result != nil {
			// 排除 spark 影子:其 codex_* 仅由 QueryUsage(/wham/usage bengalfox)更新(外审第7轮 P1)。
			if account.Type == service.AccountTypeOAuth && !account.IsShadow() {
				h.gatewayService.UpdateCodexUsageSnapshotFromHeaders(c.Request.Context(), account.ID, result.ResponseHeaders)
			}
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), true, result.FirstTokenMs)
		} else {
			h.gatewayService.ReportOpenAIAccountScheduleResult(account, openAIAccountScheduleModel(c, account, requestModel, false, result), true, nil)
		}

		userAgent := c.GetHeader("User-Agent")
		if result != nil && imagePricing != nil {
			result.ImageQualityPricing = imagePricing
		}
		clientIP := ip.GetClientIP(c)
		requestPayloadHash := service.HashUsageRequestPayload(body)
		if parsed.Multipart {
			requestPayloadHash = service.HashUsageRequestPayload([]byte(parsed.StickySessionSeed()))
		}
		inboundEndpoint := GetInboundEndpoint(c)
		upstreamEndpoint := GetUpstreamEndpoint(c, account.Platform)
		quotaPlatform := service.QuotaPlatform(c.Request.Context(), apiKey)

		upstreamModel := ""
		if result != nil {
			upstreamModel = result.UpstreamModel
		}
		sessionID := service.ExtractClientSessionID(c)
		channelUsageFields := clientRequestedUsageFields(c, channelMapping, requestModel, upstreamModel)
		record := func(ctx context.Context) error {
			if err := h.gatewayService.RecordUsage(ctx, &service.OpenAIRecordUsageInput{
				Result:             result,
				APIKey:             apiKey,
				User:               apiKey.User,
				Account:            account,
				Subscription:       subscription,
				InboundEndpoint:    inboundEndpoint,
				UpstreamEndpoint:   upstreamEndpoint,
				UserAgent:          userAgent,
				IPAddress:          clientIP,
				RequestPayloadHash: requestPayloadHash,
				APIKeyService:      h.apiKeyService,
				QuotaPlatform:      quotaPlatform,
				SessionID:          sessionID,
				ChannelUsageFields: channelUsageFields,
			}); err != nil {
				logger.L().With(
					zap.String("component", "handler.openai_gateway.images"),
					zap.Int64("user_id", subject.UserID),
					zap.Int64("api_key_id", apiKey.ID),
					zap.Any("group_id", apiKey.GroupID),
					zap.String("model", clientRequestModel),
					zap.Int64("account_id", account.ID),
				).Error("openai.images.record_usage_failed", zap.Error(err))
				return err
			}
			return nil
		}
		if result != nil && len(result.AtlasCloudImageResponse) > 0 {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), time.Minute)
			if imagePricing != nil {
				if err := imagePricing.MarkSettlementPending(ctx); err != nil {
					cancel()
					h.imageQualityErrorResponse(c, http.StatusServiceUnavailable, "image_audit_unavailable", "Image generated but settlement was not started; do not resubmit", imagePricing)
					return
				}
			}
			billingErr := record(ctx)
			if billingErr != nil {
				if imagePricing != nil {
					_ = imagePricing.MarkSettlementUnknown(ctx)
					h.imageQualityErrorResponse(c, http.StatusServiceUnavailable, "billing_state_unavailable", "Image settlement needs reconciliation; do not resubmit generation", imagePricing)
				} else {
					h.errorResponse(c, http.StatusServiceUnavailable, "billing_state_unavailable", "Image settlement is unavailable; do not resubmit generation")
				}
				cancel()
				return
			}
			cancel()
			if imagePricing != nil {
				ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 10*time.Second)
				err := imagePricing.MarkSettled(ctx, imageClaimID, result.RequestID)
				cancel()
				if err != nil {
					_ = imagePricing.MarkReceiptUnavailable(c.Request.Context())
					reqLog.Error("openai.images.receipt_persistence_failed", zap.Any("image_outcome", imagePricing.Outcome()), zap.Error(err))
					h.imageQualityErrorResponse(c, http.StatusServiceUnavailable, "image_receipt_unavailable", "Image charged but receipt persistence is unavailable; do not resubmit", imagePricing)
					return
				}
				var response map[string]any
				if err := json.Unmarshal(result.AtlasCloudImageResponse, &response); err != nil {
					h.imageQualityErrorResponse(c, http.StatusServiceUnavailable, "image_delivery_unavailable", "Image charged but response is unavailable; do not resubmit", imagePricing)
					return
				}
				response["billing"] = imagePricing.Receipt()
				if library := service.CompleteStudioImages(c, result.StudioImageOutputs); library != nil {
					response["library"] = library
				}
				c.JSON(http.StatusOK, response)
				return
			}
			if service.StudioLibraryRequested(c) {
				var response map[string]any
				if json.Unmarshal(result.AtlasCloudImageResponse, &response) == nil {
					if library := service.CompleteStudioImages(c, result.StudioImageOutputs); library != nil {
						response["library"] = library
					}
					c.JSON(http.StatusOK, response)
				} else {
					c.Data(http.StatusOK, "application/json", result.AtlasCloudImageResponse)
				}
			} else {
				c.Data(http.StatusOK, "application/json", result.AtlasCloudImageResponse)
			}
		} else {
			h.submitMandatoryUsageRecordTask(c.Request.Context(), func(ctx context.Context) { _ = record(ctx) })
		}

		reqLog.Debug("openai.images.request_completed",
			zap.Int64("account_id", account.ID),
			zap.Int("switch_count", switchCount),
		)
		return
	}
}

func (h *OpenAIGatewayHandler) imageQualityErrorResponse(c *gin.Context, status int, code, message string, snapshot *service.ImageQualityPriceSnapshot) {
	response := gin.H{
		"error":         gin.H{"type": code, "code": code, "message": message},
		"image_outcome": snapshot.Outcome(),
	}
	if snapshot.Outcome().BillingStatus == "settled" {
		response["billing"] = snapshot.Receipt()
	}
	c.JSON(status, response)
}

func (h *OpenAIGatewayHandler) openAIImagesJSONKeepaliveInterval() time.Duration {
	if h.cfg == nil || h.cfg.Gateway.ImageNonstreamKeepaliveInterval <= 0 {
		return 0
	}
	return time.Duration(h.cfg.Gateway.ImageNonstreamKeepaliveInterval) * time.Second
}

func isMultipartImagesContentType(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "multipart/form-data")
}
