CREATE INDEX "idx_comments_parent_id" ON "public"."comments" USING BTREE ("parent_id" ASC);
CREATE INDEX "idx_comments_author_id" ON "public"."comments" USING BTREE ("author_id" ASC);
