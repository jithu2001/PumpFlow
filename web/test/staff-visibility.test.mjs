import { after, before, test } from 'node:test'
import assert from 'node:assert/strict'
import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import TestRenderer, { act } from 'react-test-renderer'
import { createServer } from 'vite'

let server
let NozzleRow
let ReadingForm
let OverviewStatsCards
let navigationForRole
let WorkHoursFilters
let WorkHoursPage

before(async () => {
  server = await createServer({ server: { middlewareMode: true }, appType: 'custom', logLevel: 'error' })
  ;({ NozzleRow, ReadingForm, OverviewStatsCards, navigationForRole, WorkHoursFilters, WorkHoursPage } = await server.ssrLoadModule('/src/main.tsx'))
})

after(async () => { if (server) await server.close() })

const nozzle = { id: 1, identifier: 'N1', name: 'Pump 1', product: 'Diesel', product_id: 1, current_ml: 123456, enabled: true, status: 'available', employee: null }
const current = { id: 1, check_in_at: '2026-12-30T08:00:00Z', nozzles: [{ id: 1, identifier: 'N1', effective_opening_ml: 123456 }] }
const render = (Component, props) => renderToStaticMarkup(React.createElement(Component, props))

test('staff navigation does not include history, while admin navigation does', () => {
  assert.equal(navigationForRole(false).some(([id]) => id === 'history'), false)
  assert.equal(navigationForRole(true).some(([id]) => id === 'history'), true)
})

test('staff overview omits sales and completed-work cards', () => {
  const overview = { today_ml: 100000, month_ml: 200000 }
  const overviewStats = { on_duty: 2, late_today: 1, unclosed: 2 }
  const props = { overview, overviewStats, available: 3, occupied: 1, current }
  const staff = render(OverviewStatsCards, { ...props, admin: false })
  const admin = render(OverviewStatsCards, { ...props, admin: true })
  assert.match(staff, /Available nozzles/)
  assert.match(staff, /Your duty status/)
  assert.doesNotMatch(staff, /confirmed sales|Completed sessions|Total working time/i)
  assert.match(admin, /Today’s confirmed sales/)
  assert.match(admin, /This month/)
})

test('staff nozzle rows hide confirmed readings while admin rows retain them', () => {
  const staff = render(NozzleRow, { n: nozzle, showReading: false })
  const admin = render(NozzleRow, { n: nozzle, showReading: true })
  assert.match(staff, /N1/)
  assert.doesNotMatch(staff, /123\.456|Confirmed reading/)
  assert.match(admin, /123\.456/)
  assert.match(admin, /Confirmed reading/)
})

test('staff can enter readings without seeing expected or opening values', () => {
  const props = { nozzles: [nozzle], current, submit: () => {}, busy: false }
  const checkin = render(ReadingForm, { ...props, mode: 'checkin', showReadings: false })
  const checkout = render(ReadingForm, { ...props, mode: 'checkout', showReadings: false })
  const adminCheckin = render(ReadingForm, { ...props, mode: 'checkin', showReadings: true })
  assert.match(checkin, /N1/)
  assert.doesNotMatch(checkin, /123\.456|Expected/)
  assert.match(checkout, /Reading in litres/)
  assert.doesNotMatch(checkout, /123\.456|Opening/)
  assert.match(adminCheckin, /Expected/)
  assert.match(adminCheckin, /123\.456/)
})

const twoNozzleDuty = { id: 4, check_in_at: '2026-12-30T08:00:00Z', nozzles: [{ id: 1, identifier: 'N1' }, { id: 2, identifier: 'N2' }] }
const formEvent = { preventDefault() {} }
const findButton = (root, label) => root.findAllByType('button').find(button => button.children.some(child => typeof child === 'string' && child.includes(label)))

test('checkout reviews entered values once and preserves them when editing', async () => {
  const calls = []
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, submit: (...args) => { calls.push(args) } })) })
  let inputs = view.root.findAllByType('input')
  assert.equal(inputs.length, 2)
  await act(async () => { inputs[0].props.onChange({ target: { value: '130.100' } }); inputs[1].props.onChange({ target: { value: '240.000' } }) })
  await act(async () => { view.root.findByType('form').props.onSubmit(formEvent) })
  assert.equal(calls.length, 0, 'review must not submit checkout')
  assert.equal(view.root.findAllByType('input').length, 0, 'review must not ask for readings again')
  const reviewRows = () => view.root.findAllByProps({ className: 'review-reading' }).map(row => [row.findByType('span').children.join(''), row.findByType('strong').children.join('')])
  assert.deepEqual(reviewRows(), [['N1', '130.100 L'], ['N2', '240.000 L']])
  await act(async () => { findButton(view.root, 'Edit readings').props.onClick() })
  inputs = view.root.findAllByType('input')
  assert.deepEqual(inputs.map(input => input.props.value), ['130.100', '240.000'])
  await act(async () => { inputs[0].props.onChange({ target: { value: '131.000' } }) })
  await act(async () => { view.root.findByType('form').props.onSubmit(formEvent) })
  assert.deepEqual(reviewRows(), [['N1', '131.000 L'], ['N2', '240.000 L']])
  await act(async () => { findButton(view.root, 'Confirm check-out').props.onClick() })
  assert.equal(calls.length, 1)
  assert.deepEqual(calls[0][0], [{ nozzle_id: 1, litres: '131.000' }, { nozzle_id: 2, litres: '240.000' }])
  assert.ok(calls[0][1], 'confirmation supplies an idempotency key')
  view.unmount()
})

test('checkout blocks invalid readings before review or submission', async () => {
  const calls = []
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, submit: (...args) => calls.push(args) })) })
  const inputs = view.root.findAllByType('input')
  await act(async () => { inputs[0].props.onChange({ target: { value: '130.100' } }); inputs[1].props.onChange({ target: { value: '240.0001' } }) })
  await act(async () => { view.root.findByType('form').props.onSubmit(formEvent) })
  assert.equal(calls.length, 0)
  assert.match(JSON.stringify(view.toJSON()), /Nozzle N2: enter a non-negative reading/)
  assert.equal(view.root.findAllByType('input').length, 2)
  view.unmount()
})

test('repeated confirmation does not send concurrent checkout requests and retries reuse the key', async () => {
  const calls = []
  let release
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, submit: (...args) => { calls.push(args); return new Promise(resolve => { release = resolve }) } })) })
  const inputs = view.root.findAllByType('input')
  await act(async () => { inputs[0].props.onChange({ target: { value: '130' } }); inputs[1].props.onChange({ target: { value: '240' } }) })
  await act(async () => { view.root.findByType('form').props.onSubmit(formEvent) })
  const confirm = findButton(view.root, 'Confirm check-out')
  await act(async () => { confirm.props.onClick(); confirm.props.onClick() })
  assert.equal(calls.length, 1)
  await act(async () => { release() })
  await act(async () => { confirm.props.onClick() })
  assert.equal(calls.length, 2)
  assert.equal(calls[0][1], calls[1][1], 'a retry must reuse the review’s idempotency key')
  await act(async () => { release() })
  view.unmount()
})

test('check-in still submits directly after entering an opening reading', async () => {
  const calls = []
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkin', nozzles: [nozzle], current: null, showReadings: false, busy: false, submit: (...args) => calls.push(args) })) })
  await act(async () => { view.root.findByType('input').props.onChange({ target: { checked: true } }) })
  const input = view.root.findAllByType('input').find(item => item.props.placeholder === 'Reading in litres')
  await act(async () => { input.props.onChange({ target: { value: '123.456' } }) })
  await act(async () => { view.root.findByType('form').props.onSubmit(formEvent) })
  assert.equal(calls.length, 1)
  assert.deepEqual(calls[0][0], [{ nozzle_id: 1, litres: '123.456' }])
  view.unmount()
})

test('a failed confirmation keeps the review available and permits editing', async () => {
  let edits = 0
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, onEdit: () => { edits++ }, submit: async () => { throw new Error('Please check the closing reading') } })) })
  const inputs = view.root.findAllByType('input')
  await act(async () => { inputs[0].props.onChange({ target: { value: '130.100' } }); inputs[1].props.onChange({ target: { value: '240.000' } }) })
  await act(async () => { view.root.findByType('form').props.onSubmit(formEvent) })
  await act(async () => { findButton(view.root, 'Confirm check-out').props.onClick(); await Promise.resolve() })
  assert.match(JSON.stringify(view.toJSON()), /Please check the closing reading/)
  assert.equal(view.root.findAllByType('input').length, 0)
  await act(async () => { findButton(view.root, 'Edit readings').props.onClick() })
  assert.equal(edits, 1)
  assert.deepEqual(view.root.findAllByType('input').map(input => input.props.value), ['130.100', '240.000'])
  view.unmount()
})

test('work hours is admin only and shift scheduling is available', () => {
  assert.equal(navigationForRole(false).some(([id]) => id === 'work-hours'), false)
  assert.equal(navigationForRole(true).some(([id]) => id === 'work-hours'), true)
  for (const admin of [true, false]) assert.equal(navigationForRole(admin).some(([id]) => id === 'shifts'), true)
})
test('work hours period buttons select day, week, and month', () => {
  const calls=[]
  const view=TestRenderer.create(React.createElement(WorkHoursFilters,{period:'week',onPeriod:value=>calls.push(value)}))
  const buttons=view.root.findAllByType('button')
  assert.deepEqual(buttons.map(b=>b.children.join('')),['Day','Week','Month'])
  assert.deepEqual(buttons.map(b=>b.props['aria-pressed']),[false,true,false])
  buttons[0].props.onClick(); buttons[2].props.onClick()
  assert.deepEqual(calls,['day','month'])
  view.unmount()
})

test('work hours shift filter applies to report and CSV export', async () => {
  const previousFetch = globalThis.fetch
  const paths = []
  globalThis.fetch = async path => { paths.push(path); return { ok: true, json: async () => ({ start_date:'2026-12-01', end_date:'2026-12-31', as_of:'2026-12-30T00:00:00Z', staff:[] }) } }
  let view
  try {
    await act(async () => { view=TestRenderer.create(React.createElement(WorkHoursPage,{shifts:[{id:7,name:'Morning',enabled:true}]})) })
    assert.equal(paths.length,1)
    const select=view.root.findByType('select')
    assert.ok(select.findAllByType('option').some(option => option.props.value === 'unassigned'))
    await act(async () => { select.props.onChange({target:{value:'7'}}) })
    assert.equal(new URL(paths.at(-1),'http://localhost').searchParams.get('shift_id'),'7')
    assert.equal(new URL(view.root.findByType('a').props.href,'http://localhost').searchParams.get('shift_id'),'7')
    await act(async () => { select.props.onChange({target:{value:'unassigned'}}) })
    assert.equal(new URL(paths.at(-1),'http://localhost').searchParams.get('shift_id'),'unassigned')
  } finally { if(view)view.unmount();globalThis.fetch=previousFetch }
})
