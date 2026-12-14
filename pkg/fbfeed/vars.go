package fbfeed

// Variable builders for the feed queries. The __relay_internal__pv__*
// provider flags are mandatory: the server rejects the request with
// missing_required_variable_value without them (verified live 2026-12-13).

func groupFeedVars(groupID, cursor string, count int) map[string]any {
	var cur any
	if cursor != "" {
		cur = cursor
	}
	vars := map[string]any{
		"id": groupID, "count": count, "cursor": cur,
		"feedLocation": "GROUP", "feedType": "DISCUSSION",
		"feedbackSource": 0, "sortingSetting": "CHRONOLOGICAL",
		"scale": 1, "stream_initial_count": 1, "useDefaultActor": false,
		"privacySelectorRenderLocation": "COMET_STREAM",
		"referringStoryRenderLocation":  nil,
		"filterTopicId":                 nil,
		"focusCommentID":                nil,
		"renderLocation":                "group",
		"youthIntegrityHostID":          nil,
		"__relay_internal__pv__GHLShouldChangeAdIdFieldNamerelayprovider":                           true,
		"__relay_internal__pv__GHLShouldChangeSponsoredDataFieldNamerelayprovider":                  true,
		"__relay_internal__pv__CometFeedStory_enable_reactor_facepilerelayprovider":                 false,
		"__relay_internal__pv__CometFeedStory_enable_social_bubblesrelayprovider":                   false,
		"__relay_internal__pv__CometFeedStory_enable_post_permalink_white_space_clickrelayprovider": false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":               true,
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider":              false,
		"__relay_internal__pv__IsWorkUserrelayprovider":                                             false,
		"__relay_internal__pv__TestPilotShouldIncludeDemoAdUseCaserelayprovider":                    false,
		"__relay_internal__pv__FBReels_deprecate_short_form_video_context_gkrelayprovider":          true,
		"__relay_internal__pv__CometUFI_dedicated_comment_routable_dialog_gkrelayprovider":          true,
		"__relay_internal__pv__FBReels_enable_view_dubbed_audio_type_gkrelayprovider":               true,
		"__relay_internal__pv__CometFeedShareMedia_shouldPrefetchShareImagerelayprovider":           true,
		"__relay_internal__pv__CometImmersivePhotoCanUserDisable3DMotionrelayprovider":              false,
		"__relay_internal__pv__WorkCometIsEmployeeGKProviderrelayprovider":                          false,
		"__relay_internal__pv__IsMergQAPollsrelayprovider":                                          false,
		"__relay_internal__pv__FBReelsMediaFooter_comet_enable_reels_ads_gkrelayprovider":           true,
		"__relay_internal__pv__CometUFIReactionsEnableShortNamerelayprovider":                       false,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":                     "AUTO_TRANSLATE",
		"__relay_internal__pv__CometUFIShareActionMigrationrelayprovider":                           true,
		"__relay_internal__pv__CometUFISingleLineUFIrelayprovider":                                  true,
		"__relay_internal__pv__relay_provider_comet_ufi_ssr_seo_deferrelayprovider":                 true,
		"__relay_internal__pv__FBReelsIFUTileContent_reelsIFUPlayOnHoverrelayprovider":              true,
		"__relay_internal__pv__GroupsCometGYSJFeedItemHeightrelayprovider":                          206,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider":        false,
		"__relay_internal__pv__ShouldEnableBakedInTextStoriesrelayprovider":                         false,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                            false,
	}
	return vars
}

func homeFeedVars(cursor string, count int) map[string]any {
	return homeFeedVarsOrder(cursor, count, "MOST_RECENT")
}

func homeFeedVarsOrder(cursor string, count int, orderby string) map[string]any {
	var cur any
	if cursor != "" {
		cur = cursor
	}
	vars := map[string]any{
		"count": count, "cursor": cur, "feedLocation": "NEWSFEED",
		"feedStyle": "DEFAULT", "feedbackSource": 1,
		"orderby": []string{orderby}, "scale": 1,
		"privacySelectorRenderLocation": "COMET_STREAM",
		"renderLocation":                "homepage_stream", "refreshMode": "AUTO",
		"useDefaultActor": false, "connectionClass": "EXCELLENT",
		"RELAY_INCREMENTAL_DELIVERY":    true,
		"clientSession":                 nil,
		"experimentalValues":            nil,
		"focusCommentID":                nil,
		"referringStoryRenderLocation":  nil,
		"recentVPVs":                    []any{},
		"shouldChangeBRSLabelFieldName": false,
		"shouldObfuscateCategoryField":  true,
		"shouldUseBRSLabelFieldNameV1":  false,
		"shouldUseBRSLabelFieldNameV2":  false,
		"__relay_internal__pv__GHLShouldChangeSponsoredAuctionDistanceFieldNamerelayprovider":       true,
		"__relay_internal__pv__GHLShouldUseSponsoredAuctionLabelFieldNameV1relayprovider":           true,
		"__relay_internal__pv__GHLShouldUseSponsoredAuctionLabelFieldNameV2relayprovider":           false,
		"__relay_internal__pv__GHLShouldChangeSponsoredDataFieldNamerelayprovider":                  true,
		"__relay_internal__pv__GHLShouldChangeAdIdFieldNamerelayprovider":                           true,
		"__relay_internal__pv__CometAdsSlotFillLoggingEnabledrelayprovider":                         true,
		"__relay_internal__pv__CometFeedStory_enable_reactor_facepilerelayprovider":                 false,
		"__relay_internal__pv__CometFeedStory_enable_social_bubblesrelayprovider":                   false,
		"__relay_internal__pv__CometFeedStory_enable_post_permalink_white_space_clickrelayprovider": false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":               true,
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider":              false,
		"__relay_internal__pv__IsWorkUserrelayprovider":                                             false,
		"__relay_internal__pv__TestPilotShouldIncludeDemoAdUseCaserelayprovider":                    false,
		"__relay_internal__pv__FBReels_deprecate_short_form_video_context_gkrelayprovider":          true,
		"__relay_internal__pv__CometUFI_dedicated_comment_routable_dialog_gkrelayprovider":          true,
		"__relay_internal__pv__FBReels_enable_view_dubbed_audio_type_gkrelayprovider":               true,
		"__relay_internal__pv__CometFeedShareMedia_shouldPrefetchShareImagerelayprovider":           true,
		"__relay_internal__pv__CometImmersivePhotoCanUserDisable3DMotionrelayprovider":              false,
		"__relay_internal__pv__WorkCometIsEmployeeGKProviderrelayprovider":                          false,
		"__relay_internal__pv__IsMergQAPollsrelayprovider":                                          false,
		"__relay_internal__pv__FBReelsMediaFooter_comet_enable_reels_ads_gkrelayprovider":           true,
		"__relay_internal__pv__CometUFIReactionsEnableShortNamerelayprovider":                       false,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":                     "AUTO_TRANSLATE",
		"__relay_internal__pv__CometUFIShareActionMigrationrelayprovider":                           true,
		"__relay_internal__pv__CometUFISingleLineUFIrelayprovider":                                  true,
		"__relay_internal__pv__relay_provider_comet_ufi_ssr_seo_deferrelayprovider":                 true,
		"__relay_internal__pv__FBReelsIFUTileContent_reelsIFUPlayOnHoverrelayprovider":              true,
		"__relay_internal__pv__GroupsCometGYSJFeedItemHeightrelayprovider":                          206,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider":        false,
		"__relay_internal__pv__ShouldEnableBakedInTextStoriesrelayprovider":                         false,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                            true,
	}
	return vars
}

func commentsVars(feedbackID, loc, cursor string) map[string]any {
	var cur any
	if cursor != "" {
		cur = cursor
	}
	return map[string]any{
		"id":                   feedbackID,
		"commentsAfterCount":   -1,
		"commentsAfterCursor":  cur,
		"commentsBeforeCount":  nil,
		"commentsBeforeCursor": nil,
		"commentsIntentToken":  "REVERSE_CHRONOLOGICAL_UNFILTERED_INTENT_V1",
		"feedLocation":         loc,
		"feedbackSource":       2,
		"focusCommentID":       nil,
		"scale":                1,
		"targetDialect":        "comments",
		"useDefaultActor":      false,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":        "AUTO_TRANSLATE",
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider": false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":  true,
		"__relay_internal__pv__IsWorkUserrelayprovider":                                false,
	}
}

func repliesVars(feedbackID, expansionToken, loc, cursor string) map[string]any {
	var tok any = expansionToken
	if cursor != "" {
		tok = cursor
	}
	return map[string]any{
		"clientKey":       nil,
		"expansionToken":  tok,
		"feedLocation":    loc,
		"focusCommentID":  nil,
		"scale":           2,
		"useDefaultActor": false,
		"id":              feedbackID,
		"__relay_internal__pv__CometUFICommentAutoTranslationTyperelayprovider":        "AUTO_TRANSLATE",
		"__relay_internal__pv__CometUFICommentAvatarStickerAnimatedImagerelayprovider": false,
		"__relay_internal__pv__CometUFICommentActionLinksRewriteEnabledrelayprovider":  true,
		"__relay_internal__pv__IsWorkUserrelayprovider":                                false,
	}
}

func joinedGroupsVars(cursor string) map[string]any {
	var cur any
	if cursor != "" {
		cur = cursor
	}
	return map[string]any{"count": 20, "cursor": cur, "scale": 1}
}

// storiesTrayVars builds the StoriesTrayRectangularRootQuery variables
// (captured from browser traffic; __relay_internal__ providers are
// mandatory or the server rejects the request).
func storiesTrayVars(buckets int) map[string]any {
	return map[string]any{
		"blur":              10,
		"bucketsToFetch":    buckets,
		"isFbNotesIncluded": false,
		"scale":             1,
		"__relay_internal__pv__StoriesTrayTileCoverImageWidthrelayprovider":                  110,
		"__relay_internal__pv__StoriesTrayTileCoverImageHeightrelayprovider":                 160,
		"__relay_internal__pv__StoriesShouldIncludeFbNotesrelayprovider":                     false,
		"__relay_internal__pv__StoriesTrayTileShouldSkipPrefetchImageURIrelayprovider":       false,
		"__relay_internal__pv__StoriesTrayProfessionalInset3DEnabledrelayprovider":           true,
		"__relay_internal__pv__StoriesShouldEnableVideoAutoplayrelayprovider":                true,
		"__relay_internal__pv__StoriesShouldEnablePhotosensitiveContentWarningrelayprovider": false,
	}
}

// storyViewerVars builds the StoriesViewerBucketPrefetcher variables
// for one bucket (captured from browser traffic).
func storyViewerVars(bucketID string) map[string]any {
	return map[string]any{
		"bucketIDs":                       []string{bucketID},
		"scale":                           2,
		"blur":                            10,
		"shouldEnableArmadilloStoryReply": true,
		"shouldEnableLiveInStories":       true,
		"feedbackSource":                  65,
		"useDefaultActor":                 false,
		"feedLocation":                    "COMET_MEDIA_VIEWER",
		"focusCommentID":                  nil,
		"shouldDeferLoad":                 false,
		"isStoriesArchive":                false,
		"__relay_internal__pv__IsWorkUserrelayprovider": false,
	}
}
