CREATE INDEX "idx_chat_threads_user_id" ON "public"."chat_threads" USING BTREE ("user_id" ASC);
CREATE INDEX "idx_reading_sessions_article_id" ON "public"."reading_sessions" USING BTREE ("article_id" ASC);
