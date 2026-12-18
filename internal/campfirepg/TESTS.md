# Campfire test inventory

Source revision `8a58768a38d3a6e77cdedcf4a0d39fef66e0fe93` in the sibling `once-campfire` checkout. The table covers 146 Ruby test files. Counts are static declarations beginning with `test` and a quoted name or `def test_`. Dynamic cases and runtime skips can change the executed counts. Paths are relative to the original test directory.

The [port ledger](PORT.md) tracks the smaller set of behaviors exercised in Go. The last column records which upstream files ran in the comparison.

| Test file | Declarations | Ran in Rails |
|---|---:|---|
| `bin/boot_test.rb` | 7 |  |
| `channels/application_cable/connection_test.rb` | 10 | Yes |
| `channels/presence_channel_test.rb` | 10 | Yes |
| `channels/room_messages_channel_test.rb` | 8 | Yes |
| `channels/unread_rooms_channel_test.rb` | 3 | Yes |
| `controllers/accounts/bots/keys_controller_test.rb` | 1 |  |
| `controllers/accounts/bots_controller_test.rb` | 7 |  |
| `controllers/accounts/custom_emojis_controller_test.rb` | 8 | [Yes](PORT.md#custom-emoji) |
| `controllers/accounts/custom_styles_controller_test.rb` | 7 |  |
| `controllers/accounts/imports/retries_controller_test.rb` | 3 |  |
| `controllers/accounts/imports_controller_test.rb` | 5 |  |
| `controllers/accounts/join_codes_controller_test.rb` | 2 | Yes |
| `controllers/accounts/logos_controller_test.rb` | 6 |  |
| `controllers/accounts/users_controller_test.rb` | 3 |  |
| `controllers/accounts_controller_test.rb` | 10 |  |
| `controllers/active_storage_authentication_test.rb` | 4 | Yes |
| `controllers/active_storage_processed_representations_test.rb` | 6 | Yes |
| `controllers/autocompletable/custom_emojis_controller_test.rb` | 3 | [Yes](PORT.md#custom-emoji) |
| `controllers/autocompletable/users_controller_test.rb` | 5 | [Yes](PORT.md#people-and-mentions) |
| `controllers/cached_responses_test.rb` | 17 |  |
| `controllers/concerns/block_banned_requests_test.rb` | 3 |  |
| `controllers/fetch_metadata_test.rb` | 7 |  |
| `controllers/first_runs_controller_test.rb` | 5 | Yes |
| `controllers/fragment_cache_test.rb` | 10 |  |
| `controllers/messages/boosts/by_bots_controller_test.rb` | 13 |  |
| `controllers/messages/boosts_controller_test.rb` | 5 | [Yes](PORT.md#message-boosts) |
| `controllers/messages/by_bots_controller_test.rb` | 31 |  |
| `controllers/messages_caching_test.rb` | 4 |  |
| `controllers/messages_controller_test.rb` | 25 | Yes |
| `controllers/qr_code_controller_test.rb` | 3 |  |
| `controllers/ranged_downloads_test.rb` | 3 |  |
| `controllers/rooms/closeds_controller_test.rb` | 9 | Yes |
| `controllers/rooms/directs_controller_test.rb` | 6 | Yes |
| `controllers/rooms/involvements_controller_test.rb` | 5 | Yes |
| `controllers/rooms/opens_controller_test.rb` | 9 | Yes |
| `controllers/rooms/refreshes_controller_test.rb` | 6 |  |
| `controllers/rooms_controller_test.rb` | 14 | Yes |
| `controllers/searches_controller_test.rb` | 7 | Yes |
| `controllers/sessions/password_resets_controller_test.rb` | 11 | Yes |
| `controllers/sessions/transfers_controller_test.rb` | 6 |  |
| `controllers/sessions_controller_test.rb` | 15 | Yes |
| `controllers/unfurl_links_controller_test.rb` | 12 |  |
| `controllers/users/avatars_controller_test.rb` | 4 |  |
| `controllers/users/bans_controller_test.rb` | 8 |  |
| `controllers/users/email_verifications_controller_test.rb` | 9 | Yes |
| `controllers/users/profiles_controller_test.rb` | 24 | Yes |
| `controllers/users/push_subscriptions_controller_test.rb` | 12 |  |
| `controllers/users/sidebars_controller_test.rb` | 6 | [Yes](PORT.md) |
| `controllers/users_controller_test.rb` | 13 | Yes |
| `controllers/video_playback_test.rb` | 1 |  |
| `controllers/welcome_controller_test.rb` | 2 | Yes |
| `helpers/content_filters_test.rb` | 20 | Yes |
| `helpers/custom_emojis_helper_test.rb` | 5 | [Yes](PORT.md#custom-emoji) |
| `helpers/messages_helper_test.rb` | 18 |  |
| `helpers/rich_text_helper_test.rb` | 4 | Yes |
| `integration/content_security_policy_test.rb` | 11 |  |
| `lib/rails_ext/action_text_attachables_test.rb` | 4 |  |
| `lib/rails_ext/actiontext_opengraph_embeds_test.rb` | 10 |  |
| `lib/rails_ext/byte_size_test.rb` | 2 |  |
| `lib/rails_ext/container_duration_audio_analyzer_test.rb` | 2 |  |
| `lib/rails_ext/email_settings_test.rb` | 10 |  |
| `lib/rails_ext/log_scrubbing_formatter_test.rb` | 8 |  |
| `lib/rails_ext/sqlite_unicode_casefold_test.rb` | 4 |  |
| `lib/restricted_http/private_network_guard_test.rb` | 24 |  |
| `lib/sqlite_wal_checkpoint_test.rb` | 16 |  |
| `lib/vips_loader_policy_test.rb` | 17 |  |
| `lib/web_push/connections_test.rb` | 14 |  |
| `lib/web_push/persistent_request_test.rb` | 6 |  |
| `lib/web_push/pool_test.rb` | 2 |  |
| `mailers/passwords_mailer_test.rb` | 1 | Yes |
| `mailers/users_mailer_test.rb` | 2 | Yes |
| `middleware/uploaded_script_guard_test.rb` | 5 |  |
| `models/account/joinable_test.rb` | 2 |  |
| `models/account_test.rb` | 7 |  |
| `models/action_text_attachment_test.rb` | 3 | Yes |
| `models/ban_test.rb` | 2 |  |
| `models/custom_emoji_test.rb` | 8 | [Yes](PORT.md#custom-emoji) |
| `models/first_run_test.rb` | 3 | Yes |
| `models/import/archive_test.rb` | 6 |  |
| `models/import/discord/text_test.rb` | 5 |  |
| `models/import/discord_test.rb` | 10 |  |
| `models/import/download_test.rb` | 6 |  |
| `models/import/origin_test.rb` | 2 |  |
| `models/import/slack/people_test.rb` | 2 |  |
| `models/import/slack/text_test.rb` | 6 |  |
| `models/import/slack_test.rb` | 6 |  |
| `models/import/writer_test.rb` | 3 |  |
| `models/import_test.rb` | 5 |  |
| `models/membership_test.rb` | 12 | Yes |
| `models/message/attachment_test.rb` | 12 | Yes |
| `models/message/creation_test.rb` | 7 | Yes |
| `models/message/mentionee_test.rb` | 2 | [Yes](PORT.md#people-and-mentions) |
| `models/message/pagination_test.rb` | 1 | Yes |
| `models/message/playable_video_test.rb` | 6 |  |
| `models/message/searchable_test.rb` | 8 | Yes |
| `models/message_test.rb` | 10 | Yes |
| `models/opengraph/document_test.rb` | 3 |  |
| `models/opengraph/fetch_test.rb` | 12 |  |
| `models/opengraph/location_test.rb` | 7 |  |
| `models/opengraph/metadata_test.rb` | 11 |  |
| `models/push/subscription_test.rb` | 18 |  |
| `models/record_cache_test.rb` | 5 |  |
| `models/response_cache_test.rb` | 4 |  |
| `models/room/messages_count_lifecycle_test.rb` | 7 |  |
| `models/room/messages_count_tasks_test.rb` | 4 |  |
| `models/room/messages_count_test.rb` | 6 |  |
| `models/room/push_test.rb` | 12 |  |
| `models/room_test.rb` | 11 | Yes |
| `models/rooms/direct_concurrency_test.rb` | 1 | Yes |
| `models/rooms/direct_test.rb` | 5 | Yes |
| `models/rooms/open_test.rb` | 2 | Yes |
| `models/session_test.rb` | 4 | Yes |
| `models/user/avatar_test.rb` | 6 |  |
| `models/user/bannable_test.rb` | 3 |  |
| `models/user/bot_test.rb` | 8 |  |
| `models/user/role_test.rb` | 3 |  |
| `models/user/transferable_test.rb` | 5 |  |
| `models/user_password_reset_test.rb` | 2 | Yes |
| `models/user_test.rb` | 18 |  |
| `models/webhook_test.rb` | 12 |  |
| `script/admin/reset_password_test.rb` | 1 |  |
| `system/boosting_messages_test.rb` | 4 | [Yes](PORT.md#message-boosts) |
| `system/catching_up_after_a_dropped_connection_test.rb` | 3 | [Yes](PORT.md#reconnecting-to-a-busy-room) |
| `system/catching_up_test.rb` | 4 |  |
| `system/choosing_a_color_scheme_test.rb` | 2 |  |
| `system/closing_notifications_test.rb` | 3 |  |
| `system/composer_test.rb` | 14 | [Yes](PORT.md#composing-editing-and-deleting) |
| `system/custom_styles_test.rb` | 1 |  |
| `system/filtering_people_test.rb` | 3 | [Yes](PORT.md#filtering-closed-room-members) |
| `system/message_id_spoofing_test.rb` | 2 | [Yes](PORT.md#message-identity) |
| `system/message_menu_test.rb` | 4 | [Yes](PORT.md#message-actions) |
| `system/messages_removed_while_away_test.rb` | 2 |  |
| `system/playing_audio_messages_test.rb` | 1 | [Yes](PORT.md#audio-playback) |
| `system/presence_test.rb` | 4 | [Yes](PORT.md#presence-and-typing) |
| `system/push_subscription_resync_test.rb` | 2 |  |
| `system/reconnecting_test.rb` | 3 | [Yes](PORT.md#reconnecting-to-a-busy-room) |
| `system/recording_voice_notes_test.rb` | 5 |  |
| `system/sending_messages_test.rb` | 9 | [Yes](PORT.md#composing-editing-and-deleting) |
| `system/session_reset_test.rb` | 1 |  |
| `system/sharing_files_test.rb` | 6 | [Yes](PORT.md#picture-sharing) |
| `system/starting_pings_test.rb` | 1 | [Yes](PORT.md#starting-direct-conversations) |
| `system/subscribing_to_notifications_test.rb` | 2 |  |
| `system/unfurling_links_test.rb` | 1 |  |
| `system/unread_rooms_test.rb` | 4 | [Yes](PORT.md#signed-streams-and-unread-events) |
| `system/uploading_files_test.rb` | 5 | [Yes](PORT.md#file-uploads) |
| `system/using_custom_emoji_test.rb` | 6 | [Yes](PORT.md#custom-emoji) |
| **Total** | **994** | **62 files** |
