import { z } from 'zod'

export const favoriteListSchema = z.object({
  items: z.array(z.object({
    id: z.string().uuid(),
    title: z.string(),
    author: z.string(),
    difficulty: z.number().int().min(1).max(10).nullable(),
    solved: z.boolean(),
    contest: z.object({ id: z.string().uuid(), title: z.string(), position: z.number().int().nonnegative() }).optional(),
  })),
  hasMore: z.boolean(),
})
export type FavoriteProblem = z.infer<typeof favoriteListSchema>['items'][number]
