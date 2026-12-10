import { describe, expect, test } from 'bun:test'
import { checkMapping, checked, compare, excuse, exempt, pick } from './check-api-types.mjs'

const object = (properties, required = Object.keys(properties)) => ({ type: 'object', properties, required })
const string = { type: 'string' }
const integer = { type: 'integer' }

describe('compare', () => {
  test('accepts the same shape, and fields the web type ignores', () => {
    expect(compare(object({ id: string }), object({ id: string, extra: integer }), {})).toEqual([])
  })

  test('flags a field the API does not send', () => {
    expect(compare(object({ id: string, gone: string }), object({ id: string }), {})).toEqual(['.gone: the web type reads a field the API does not send'])
  })

  test('flags a required field the API may leave out, but not an optional one', () => {
    const api = object({ id: string, note: string }, ['id'])
    expect(compare(object({ id: string, note: string }), api, {})).toEqual(['.note: the web type requires a field the API may leave out'])
    expect(compare(object({ id: string, note: string }, ['id']), api, {})).toEqual([])
  })

  test('flags another kind of value, and lets a number read an integer', () => {
    expect(compare(object({ n: string }), object({ n: integer }), {})).toEqual(['.n: the API sends integer, the web type accepts string'])
    expect(compare(object({ n: { type: 'number' } }), object({ n: integer }), {})).toEqual([])
    expect(compare(object({ n: integer }), object({ n: { type: 'number' } }), {})).toEqual(['.n: the API sends number, the web type accepts integer'])
  })

  test('lets z.coerce read a string', () => {
    expect(compare(object({ n: { type: 'integer', 'x-coerce': true } }), object({ n: string }), {})).toEqual([])
  })

  test('flags null that the web type refuses, except for arrays and maps', () => {
    expect(compare(object({ d: integer }), object({ d: { type: ['integer', 'null'] } }), {})).toEqual(['.d: the API may send null, which the web type refuses'])
    expect(compare(object({ d: { anyOf: [integer, { type: 'null' }] } }), object({ d: { type: ['integer', 'null'] } }), {})).toEqual([])
    expect(compare(object({ a: { type: 'array', items: string } }), object({ a: { type: ['array', 'null'], items: string } }), {})).toEqual([])
    expect(compare(object({ m: { type: 'object', additionalProperties: integer } }), object({ m: { type: ['object', 'null'], additionalProperties: integer } }), {})).toEqual([])
  })

  test('flags an enum without one of the API values', () => {
    const api = object({ k: { type: 'string', enum: ['a', 'b'] } })
    expect(compare(object({ k: { type: 'string', enum: ['a'] } }), api, {})).toEqual(['.k: the web type\'s enum lacks "b"'])
    expect(compare(object({ k: { type: 'string', enum: ['a', 'b', 'c'] } }), api, {})).toEqual([])
  })

  test('follows refs and array items', () => {
    const components = { Item: object({ id: integer }) }
    const api = object({ items: { type: 'array', items: { $ref: '#/components/Item' } } })
    expect(compare(object({ items: { type: 'array', items: object({ id: string }) } }), api, components)).toEqual(['.items[].id: the API sends integer, the web type accepts string'])
  })

  test('checks each shape of a union, without requiring the fields that tell them apart', () => {
    const api = object({ a: string, b: string, n: integer }, ['n'])
    const union = { anyOf: [object({ a: string, n: integer }), object({ b: string, n: string })] }
    expect(compare(union, api, {})).toEqual(['.n: the API sends integer, the web type accepts string'])
  })
})

describe('excuse', () => {
  test('drops the problems at the listed paths', () => {
    expect(excuse(['.a: x', '.ab: y'], { '.a': 'always sent' })).toEqual(['.ab: y'])
  })

  test('reports a listed path with nothing to excuse', () => {
    expect(excuse([], { '.a': 'always sent' })).toEqual(['.a: listed in sent, but the check finds nothing there to excuse'])
  })
})

describe('pick', () => {
  test('follows properties and array elements', () => {
    const schema = object({ items: { type: 'array', items: object({ id: string }) } })
    expect(pick(schema, 'items[]')).toEqual(object({ id: string }))
    expect(() => pick(schema, 'missing')).toThrow()
  })
})

describe('checkMapping', () => {
  const exported = [...checked.map(([name]) => name), ...Object.keys(exempt)]
  const goTypes = [...new Set(checked.map(([, go]) => go))]

  test('accepts the mapping as it stands', () => {
    expect(checkMapping(exported, goTypes)).toEqual([])
  })

  test('flags a schema that is neither checked nor exempt, and one that is gone', () => {
    expect(checkMapping([...exported, 'newSchema'], goTypes)).toEqual(['newSchema: check it against a Go type in checked, or say why not in exempt'])
    expect(checkMapping(exported.filter(name => name !== 'tagSchema'), goTypes)).toEqual(['tagSchema: no such schema or type is exported from shared/types'])
  })

  test('flags a Go type nothing checks, and one missing from types.json', () => {
    expect(checkMapping(exported, [...goTypes, 'extra.Type'])).toEqual(['extra.Type: in types.json but no web type is checked against it'])
    expect(checkMapping(exported, goTypes.filter(name => name !== 'tags.Tag'))[0]).toStartWith('tags.Tag: not in types.json')
  })
})
