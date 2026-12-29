import * as Schema from "effect/Schema"
export class InvalidLine extends Schema.TaggedError<InvalidLine>()("InvalidLine", {}) {}
