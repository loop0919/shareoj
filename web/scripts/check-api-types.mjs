// Checks the zod schemas in shared/types against the JSON Schemas of the API's Go response types.
//
//   bun scripts/check-api-types.mjs
//
// The Go side writes api/internal/httpapi/testdata/contract/types.json from the types the handlers encode
// (go test ./internal/httpapi -run Contract -update, in api). This script turns each zod schema below into a
// JSON Schema of what it accepts and compares the two. It fails when a zod schema
//
// - reads a field the Go type does not have,
// - requires a field the Go type may leave out (omitempty), or
// - expects another kind of value than the Go type sends (a string for a number, an object for an array, a value
//   where the API may send null, an enum without one of the API's values).
//
// A field the API sends and zod ignores is fine. Neither are the limits zod adds (lengths, patterns, ranges): the
// Go types do not carry them. Huma marks every Go slice as nullable, because a nil slice encodes as null; zod
// is not asked to accept null for arrays, since the handlers send empty lists.
//
// Every exported schema in shared/types is either checked here or listed in exempt with the reason. A new schema
// fails the check until it is one or the other, and so does a Go type in types.json that nothing checks.

import { readFileSync, readdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

const web = join(dirname(fileURLToPath(import.meta.url)), '..')
const typesDir = join(web, 'shared/types')
const contractPath = join(web, '../api/internal/httpapi/testdata/contract/types.json')

// Each zod schema and the Go type it reads. A path picks the part of the zod schema the type is: items[] is an
// element of the array items, when the response wraps the type in a list the Go code builds in place. Some Go
// types serve a list and a single item, and leave fields out of the list (omitempty). Where zod reads the single
// item, sent names those fields with the reason the route always sends them; a field listed there that the check
// no longer flags fails it, so the list stays true.
export const checked = [
  ['readinessSchema', 'problems.Readiness'],
  ['accountProblemSchema', 'problems.Problem'],
  ['accountListSchema', 'problems.Summary', 'items[]'],
  ['contestScheduleSchema', 'contests.ScheduledContest', 'items[]'],
  ['featuredPageSchema', 'problems.FeaturedPage'],
  ['featuredPlanSchema', 'problems.FeaturedPlan'],
  ['featuredPreviewProblemsSchema', 'problems.FeaturedPreviewProblem', 'items[]'],
  ['featuredApplicationsSchema', 'problems.FeaturedApplication', 'items[]'],
  ['featuredStandingsSchema', 'problems.FeaturedStandings'],
  ['folderSchema', 'folders.Folder'],
  ['folderTreeSchema', 'httpapi.folderList'],
  ['notificationsSchema', 'notifications.Notification', 'notifications[]'],
  ['postSummarySchema', 'posts.Post'],
  ['postSchema', 'posts.Post', '', { '.version': 'an owner\'s post has a version from its first save' }],
  ['publicPostSchema', 'posts.Post', '', {
    '.markdown': 'GET /posts/{id} sends the published body, which publishing needs',
    '.author': 'GET /posts/{id} names the author',
    '.publishedAt': 'GET /posts/{id} sends only published posts',
  }],
  ['postListSchema', 'posts.Post', 'items[]'],
  ['userEditorialListSchema', 'posts.Editorial', 'items[]'],
  ['problemDraftSchema', 'problems.Draft'],
  ['problemSamplesSchema', 'httpapi.publicSample', 'items[]'],
  ['publicProblemSummarySchema', 'problems.PublicProblem'],
  ['publicProblemSchema', 'problems.PublicProblem', '', {
    '.markdown': 'GET /problems/{id} sends the statement, which publishing needs',
    '.timeLimitMs': 'GET /problems/{id} sends the limit, which publishing needs',
    '.memoryLimitMb': 'GET /problems/{id} sends the limit, which publishing needs',
  }],
  ['publicProblemListSchema', 'problems.PublicProblem', 'items[]'],
  ['profileSchema', 'profiles.Profile'],
  ['profileResultSchema', 'profiles.Profile', 'profile'],
  ['tagSchema', 'tags.Tag'],
  ['tagListSchema', 'tags.Tag', 'items[]'],
]

// Exported schemas that are not checked on their own, and why.
export const exempt = {
  accountSchema: 'GET /auth/me builds it in the handler, with no Go type',
  accountsSchema: 'checked as part of profileSchema',
  difficultySchema: 'a field, checked as part of the schemas that use it',
  errorJudgeSchema: 'checked as part of problemDraftSchema',
  folderRefSchema: 'a request body; checked as part of folderTreeSchema',
  generatorSchema: 'checked as part of problemDraftSchema',
  generatorsSchema: 'checked as part of problemDraftSchema',
  marginPercentSchema: 'a field, checked as part of problemDraftSchema',
  postProblemSchema: 'checked as part of postSchema',
  problemScoringSummarySchema: 'checked as part of publicProblemSchema',
  scoringGroupSchema: 'checked as part of problemDraftSchema',
  scoringSchema: 'checked as part of problemDraftSchema',
  testFileSchema: 'checked as part of problemDraftSchema',
}

// The JSON Schema types of a schema, without null, and whether null is one of them.
function kinds(schema) {
  const type = schema.type === undefined ? [] : [schema.type].flat()
  return { types: type.filter(t => t !== 'null'), nullable: type.includes('null') }
}

// Splits a zod JSON Schema into the shapes it accepts, and whether it accepts null: nullable() and unions
// become anyOf.
function branches(schema) {
  if (!schema.anyOf && !schema.oneOf) {
    const { types, nullable } = kinds(schema)
    return { shapes: types.length || !nullable ? [schema] : [], nullable }
  }
  let nullable = false
  const shapes = []
  for (const branch of schema.anyOf ?? schema.oneOf) {
    const inner = branches(branch)
    nullable ||= inner.nullable
    shapes.push(...inner.shapes)
  }
  return { shapes, nullable }
}

// Compares what a zod schema accepts (zod) with what the Go type sends (api). Both are JSON Schemas; refs in api
// point into components. Returns the problems, each starting with its path.
export function compare(zod, api, components, path = '') {
  if (api.$ref) {
    const name = api.$ref.replace('#/components/schemas/', '')
    if (!components[name]) return [`${path || '.'}: the API schema refers to a missing ${name}`]
    return compare(zod, components[name], components, path)
  }
  const { shapes, nullable } = branches(zod)
  const sent = kinds(api)
  const where = path || '.'
  const problems = []
  if (sent.types.length === 0 || shapes.length === 0) return problems
  if (sent.nullable && !nullable && !sent.types.includes('array')) problems.push(`${where}: the API may send null, which zod refuses`)
  for (const shape of shapes) {
    const accepted = kinds(shape).types
    if (accepted.length === 0) continue
    // z.coerce turns a string or a number into its own kind.
    if (shape['x-coerce'] && sent.types.every(type => ['string', 'number', 'integer', 'boolean'].includes(type))) continue
    const fits = sent.types.every(type => accepted.includes(type) || (type === 'integer' && accepted.includes('number')))
    if (!fits) {
      problems.push(`${where}: the API sends ${sent.types.join(' or ')}, zod accepts ${accepted.join(' or ')}`)
      continue
    }
    if (shape.enum && api.enum) {
      const missing = api.enum.filter(value => !shape.enum.includes(value))
      if (missing.length) problems.push(`${where}: zod's enum lacks ${missing.map(v => JSON.stringify(v)).join(', ')}`)
    }
    if (sent.types.includes('array') && shape.items && api.items) problems.push(...compare(shape.items, api.items, components, `${path}[]`))
    if (sent.types.includes('object') && shape.properties && api.properties) {
      const required = new Set(api.required ?? [])
      for (const [name, field] of Object.entries(shape.properties)) {
        const fieldPath = `${path}.${name}`
        if (!(name in api.properties)) {
          problems.push(`${fieldPath}: zod reads a field the API does not send`)
          continue
        }
        // In a union, a required field is how zod tells the shapes apart, so the API may leave it out.
        if (shapes.length === 1 && (shape.required ?? []).includes(name) && !required.has(name)) problems.push(`${fieldPath}: zod requires a field the API may leave out`)
        problems.push(...compare(field, api.properties[name], components, fieldPath))
      }
    }
  }
  return problems
}

// Drops the problems at the paths sent names, which the route always sends, and reports a name that excused
// nothing, since the Go type changed under it.
export function excuse(problems, sent) {
  const out = problems.filter(problem => !Object.keys(sent).some(path => problem.startsWith(`${path}: `)))
  for (const path of Object.keys(sent)) {
    if (!problems.some(problem => problem.startsWith(`${path}: `))) out.push(`${path}: listed in sent, but the check finds nothing there to excuse`)
  }
  return out
}

// The part of a JSON Schema a path names: names of properties, and [] for the elements of an array.
export function pick(schema, path) {
  let part = schema
  for (const step of path.match(/[^.[\]]+|\[\]/g) ?? []) {
    part = branches(part).shapes[0]
    part = step === '[]' ? part?.items : part?.properties?.[step]
    if (!part) throw new Error(`no ${path} in the zod schema`)
  }
  return part
}

// Checks the mapping itself: every exported schema checked or exempt, no name twice, and every Go type used.
export function checkMapping(exported, goTypes) {
  const problems = []
  const named = checked.map(([zod]) => zod)
  for (const name of exported) if (!named.includes(name) && !(name in exempt)) problems.push(`${name}: check it against a Go type in checked, or say why not in exempt`)
  for (const name of [...named, ...Object.keys(exempt)]) if (!exported.includes(name)) problems.push(`${name}: no such schema is exported from shared/types`)
  for (const name of named) if (name in exempt) problems.push(`${name}: both checked and exempt`)
  const used = new Set(checked.map(([, go]) => go))
  for (const name of used) if (!goTypes.includes(name)) problems.push(`${name}: not in types.json; add it to responseTypes in api/internal/httpapi/types_contract_test.go`)
  for (const name of goTypes) if (!used.has(name)) problems.push(`${name}: in types.json but no zod schema is checked against it`)
  return problems
}

async function main() {
  const { z } = await import('zod')
  const contract = JSON.parse(readFileSync(contractPath, 'utf8'))
  const schemas = {}
  for (const file of readdirSync(typesDir).filter(f => f.endsWith('.ts')).sort()) {
    for (const [name, value] of Object.entries(await import(join(typesDir, file)))) {
      if (name.endsWith('Schema') && value instanceof z.ZodType) schemas[name] = value
    }
  }
  const problems = checkMapping(Object.keys(schemas), Object.keys(contract.types))
  // Marks z.coerce, which toJSONSchema writes as the kind it makes.
  const override = ({ zodSchema, jsonSchema }) => { if (zodSchema._zod.def.coerce) jsonSchema['x-coerce'] = true }
  for (const [name, goType, path = '', sent = {}] of checked) {
    if (!schemas[name] || !contract.types[goType]) continue
    const zod = pick(z.toJSONSchema(schemas[name], { io: 'input', unrepresentable: 'any', override }), path)
    const found = compare(zod, contract.types[goType], contract.components, path)
    problems.push(...excuse(found, sent).map(problem => `${name} against ${goType}: ${problem}`))
  }
  if (problems.length) {
    console.error(problems.join('\n'))
    console.error(`\n${problems.length} problem(s). Fix the zod schema in shared/types, or the Go type and types.json.`)
    process.exit(1)
  }
  console.log(`${checked.length} zod schemas match the API's Go types; ${Object.keys(exempt).length} are exempt.`)
}

if (import.meta.main) await main()
