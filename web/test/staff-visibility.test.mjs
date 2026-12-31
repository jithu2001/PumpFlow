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
let NozzleCorrection
let ApiError
let NotificationBar
let PasswordField
let ChangePasswordForm
let SimpleForm
let EditStaff
let ProfileButton
let MeterEventForm

before(async () => {
  server = await createServer({ server: { middlewareMode: true }, appType: 'custom', logLevel: 'error' })
  ;({ NozzleRow, ReadingForm, OverviewStatsCards, navigationForRole, WorkHoursFilters, WorkHoursPage, NozzleCorrection, ApiError, NotificationBar, PasswordField, ChangePasswordForm, SimpleForm, EditStaff, ProfileButton, MeterEventForm } = await server.ssrLoadModule('/src/main.tsx'))
})

after(async () => { if (server) await server.close() })

const nozzle = { id: 1, identifier: 'N1', name: 'Pump 1', product: 'Diesel', product_id: 1, current_ml: 123456, enabled: true, status: 'available', employee: null }
const current = { id: 1, check_in_at: '2026-12-30T08:00:00Z', nozzles: [{ id: 1, identifier: 'N1', product_id: 1, product: 'Diesel', effective_opening_ml: 123456 }] }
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

const twoNozzleDuty = { id: 4, check_in_at: '2026-12-30T08:00:00Z', nozzles: [{ id: 1, identifier: 'N1', product_id: 1, product: 'Diesel' }, { id: 2, identifier: 'N2', product_id: 1, product: 'Diesel' }] }
const formEvent = { preventDefault() {} }
const mockPreview = async () => ({preview_token:'preview-token',products:[{product_id:1,product:'Diesel',sales_ml:25000,test_ml:5000,price_paise_per_litre:9500,amount_paise:237500}]})
const readingInputs = root => root.findAllByType('input').filter(item => item.props.placeholder === 'Reading in litres')
const findButton = (root, label) => root.findAllByType('button').find(button => button.children.some(child => typeof child === 'string' && child.includes(label)))

test('checkout reviews entered values once and preserves them when editing', async () => {
  const calls = []
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, previewCheckout: mockPreview, submit: (...args) => { calls.push(args) } })) })
  let inputs = readingInputs(view.root)
  assert.equal(inputs.length, 2)
  await act(async () => { inputs[0].props.onChange({ target: { value: '130.100' } }); inputs[1].props.onChange({ target: { value: '240.000' } }) })
  await act(async () => { await view.root.findByType('form').props.onSubmit(formEvent) })
  assert.equal(calls.length, 0, 'review must not submit checkout')
  assert.equal(view.root.findAllByType('input').length, 0, 'review must not ask for readings again')
  const reviewRows = () => view.root.findAllByProps({ className: 'review-reading' }).map(row => [row.findByType('span').children.join(''), row.findByType('strong').children.join('')])
  assert.deepEqual(reviewRows(), [['N1', '130.100 L'], ['N2', '240.000 L']])
  await act(async () => { findButton(view.root, 'Edit readings').props.onClick() })
  inputs = readingInputs(view.root)
  assert.deepEqual(inputs.map(input => input.props.value), ['130.100', '240.000'])
  await act(async () => { inputs[0].props.onChange({ target: { value: '131.000' } }) })
  await act(async () => { await view.root.findByType('form').props.onSubmit(formEvent) })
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
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, previewCheckout: mockPreview, submit: (...args) => calls.push(args) })) })
  const inputs = readingInputs(view.root)
  await act(async () => { inputs[0].props.onChange({ target: { value: '130.100' } }); inputs[1].props.onChange({ target: { value: '240.0001' } }) })
  await act(async () => { await view.root.findByType('form').props.onSubmit(formEvent) })
  assert.equal(calls.length, 0)
  assert.match(JSON.stringify(view.toJSON()), /Nozzle N2: enter a non-negative reading/)
  assert.equal(readingInputs(view.root).length, 2)
  view.unmount()
})

test('repeated confirmation does not send concurrent checkout requests and retries reuse the key', async () => {
  const calls = []
  let release
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, previewCheckout: mockPreview, submit: (...args) => { calls.push(args); return new Promise(resolve => { release = resolve }) } })) })
  const inputs = readingInputs(view.root)
  await act(async () => { inputs[0].props.onChange({ target: { value: '130' } }); inputs[1].props.onChange({ target: { value: '240' } }) })
  await act(async () => { await view.root.findByType('form').props.onSubmit(formEvent) })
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
  await act(async () => { await view.root.findByType('form').props.onSubmit(formEvent) })
  assert.equal(calls.length, 1)
  assert.deepEqual(calls[0][0], [{ nozzle_id: 1, litres: '123.456' }])
  view.unmount()
})

test('a failed confirmation keeps the review available and permits editing', async () => {
  let edits = 0
  let view
  await act(async () => { view = TestRenderer.create(React.createElement(ReadingForm, { mode: 'checkout', nozzles: [], current: twoNozzleDuty, showReadings: false, busy: false, previewCheckout: mockPreview, onEdit: () => { edits++ }, submit: async () => { throw new Error('Please check the closing reading') } })) })
  const inputs = readingInputs(view.root)
  await act(async () => { inputs[0].props.onChange({ target: { value: '130.100' } }); inputs[1].props.onChange({ target: { value: '240.000' } }) })
  await act(async () => { await view.root.findByType('form').props.onSubmit(formEvent) })
  await act(async () => { findButton(view.root, 'Confirm check-out').props.onClick(); await Promise.resolve() })
  assert.match(JSON.stringify(view.toJSON()), /Please check the closing reading/)
  assert.equal(view.root.findAllByType('input').length, 0)
  await act(async () => { findButton(view.root, 'Edit readings').props.onClick() })
  assert.equal(edits, 1)
  assert.deepEqual(readingInputs(view.root).map(input => input.props.value), ['130.100', '240.000'])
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

test('checkout submits test litres and product prices and displays the server calculation', async () => {
 const calls=[],previews=[];let view
 const previewCheckout=async payload=>{previews.push(payload);return mockPreview()}
 await act(async()=>{view=TestRenderer.create(React.createElement(ReadingForm,{mode:'checkout',nozzles:[],current:twoNozzleDuty,showReadings:false,busy:false,previewCheckout,submit:(...args)=>calls.push(args)}))})
 const root=view.root
 await act(async()=>{
  readingInputs(root)[0].props.onChange({target:{value:'130'}});readingInputs(root)[1].props.onChange({target:{value:'240'}})
  root.findByProps({'aria-label':'Test litres for N1'}).props.onChange({target:{value:'5'}})
  root.findByProps({'aria-label':'Price for Diesel'}).props.onChange({target:{value:'95.00'}})
 })
 await act(async()=>{await root.findByType('form').props.onSubmit(formEvent)})
 assert.deepEqual(previews[0].tests,[{nozzle_id:1,litres:'5'}]);assert.deepEqual(previews[0].prices,[{product_id:1,price:'95.00'}])
 assert.match(JSON.stringify(view.toJSON()),/25\.000/);assert.match(JSON.stringify(view.toJSON()),/2,375.00/)
 await act(async()=>{findButton(root,'Confirm check-out').props.onClick()})
 assert.deepEqual(calls[0][2],{tests:[{nozzle_id:1,litres:'5'}],prices:[{product_id:1,price:'95.00'}],preview_token:'preview-token'})
 view.unmount()
})

test('correct last closing reading previews the employee sales and confirms the selected session', async () => {
 const previousFetch=globalThis.fetch, previousDocument=globalThis.document, requests=[];let changed=0,view
 globalThis.document={cookie:''}
 globalThis.fetch=async (path,options={})=>{
  const body=options.body?JSON.parse(options.body):null;requests.push({path,body})
  if(path.includes('/nozzles/1/history'))return {ok:true,json:async()=>[
   {id:9,employee:'Current worker',product:'Diesel',check_in_at:'2026-12-30T10:00:00Z',check_out_at:null,effective_closing_ml:null},
   {id:8,employee:'Previous worker',product:'Diesel',check_in_at:'2026-12-30T08:00:00Z',check_out_at:'2026-12-30T09:00:00Z',effective_closing_ml:100000,test_ml:5000,sales_ml:15000,price_paise_per_litre:9500}
  ]}
  if(path.endsWith('/corrections/preview'))return {ok:true,json:async()=>({preview_token:'impact-token',previous_closing_ml:100000,corrected_closing_ml:105000,previous_sales_ml:15000,corrected_sales_ml:20000,next_session_id:9,next_is_active:true,next_event_id:null,expected_opening_ml:105000})}
  return {ok:true,json:async()=>({})}
 }
 try {
  await act(async()=>{view=TestRenderer.create(React.createElement(NozzleCorrection,{nozzle,onChanged:()=>{changed++}}))})
  assert.match(JSON.stringify(view.toJSON()),/Previous worker/);assert.doesNotMatch(JSON.stringify(view.toJSON()),/Current worker/)
  const inputs=view.root.findAllByType('input')
  await act(async()=>{inputs[0].props.onChange({target:{value:'105.000'}});inputs[1].props.onChange({target:{value:'typing error'}})})
  await act(async()=>{findButton(view.root,'Preview sales change').props.onClick();await Promise.resolve()})
  assert.match(JSON.stringify(view.toJSON()),/Sales for /);assert.match(JSON.stringify(view.toJSON()),/Previous worker/)
  assert.equal(requests[1].body.session_id,8)
  await act(async()=>{findButton(view.root,'Confirm correction').props.onClick();await Promise.resolve()})
  assert.equal(requests[2].body.session_id,8);assert.equal(requests[2].body.preview_token,'impact-token');assert.equal(requests[2].body.confirm_next,true);assert.equal(changed,1)
 } finally {if(view)view.unmount();globalThis.fetch=previousFetch;globalThis.document=previousDocument}
})

test('mismatched opening lets staff request manager verification without showing confirmed reading', async () => {
 const requests=[];let view
 const submit=async()=>{throw new ApiError({error:'Nozzle N1: opening reading does not match. Check the reading or contact a manager.',code:'opening_mismatch',nozzle_id:1})}
 await act(async()=>{view=TestRenderer.create(React.createElement(ReadingForm,{mode:'checkin',nozzles:[nozzle],current:null,showReadings:false,busy:false,submit,sendReview:async value=>requests.push(value)}))})
 const root=view.root
 await act(async()=>{root.findByType('input').props.onChange({target:{checked:true}})})
 await act(async()=>{readingInputs(root)[0].props.onChange({target:{value:'125.000'}})})
 await act(async()=>{await root.findByType('form').props.onSubmit(formEvent)})
 assert.match(JSON.stringify(view.toJSON()),/opening reading does not match/);assert.doesNotMatch(JSON.stringify(view.toJSON()),/123\.456/)
 await act(async()=>{findButton(root,'Contact manager').props.onClick();await Promise.resolve()})
 assert.deepEqual(requests,[{nozzle_id:1,litres:'125.000'}]);assert.match(JSON.stringify(view.toJSON()),/Manager notified/)
 view.unmount()
})

test('admin notification bar shows unread items, supports reading, and opens nozzle review', async () => {
 const marked=[];let reviews=0,view
 const notices=[{id:1,message:'Incoming requests an opening reading review for nozzle N1.',created_at:'2026-12-30T09:00:00Z',read_at:null},{id:2,message:'Earlier update',created_at:'2026-12-29T09:00:00Z',read_at:'2026-12-30T09:00:00Z'}]
 await act(async()=>{view=TestRenderer.create(React.createElement(NotificationBar,{notices,unreadCount:1,onMark:async id=>marked.push(id),onReview:()=>{reviews++}}))})
 const toggle=view.root.findByProps({'aria-label':'Notifications 1 unread'})
 assert.equal(toggle.props['aria-expanded'],false)
 await act(async()=>{toggle.props.onClick()})
 assert.equal(view.root.findByProps({'aria-label':'Notifications'}).props.id,'admin-notification-panel')
 assert.match(JSON.stringify(view.toJSON()),/Incoming requests/)
 await act(async()=>{findButton(view.root,'Mark read').props.onClick();await Promise.resolve()})
 await act(async()=>{findButton(view.root,'Mark all read').props.onClick();await Promise.resolve()})
 assert.deepEqual(marked,[1,undefined])
 await act(async()=>{findButton(view.root,'Review nozzle readings').props.onClick()})
 assert.equal(reviews,1);assert.equal(view.root.findByProps({'aria-label':'Notifications 1 unread'}).props['aria-expanded'],false)
 view.unmount()
})
test('admin notification bar shows empty state and caps large badge counts', async () => {
 let view;await act(async()=>{view=TestRenderer.create(React.createElement(NotificationBar,{notices:[],unreadCount:123,onMark:async()=>{},onReview:()=>{}}))})
 assert.match(JSON.stringify(view.toJSON()),/99\+/)
 await act(async()=>{view.root.findByProps({'aria-label':'Notifications 99+, 123 unread'}).props.onClick()})
 assert.match(JSON.stringify(view.toJSON()),/No notifications yet/)
 await act(async()=>{view.root.findByProps({'aria-label':'Close notifications'}).props.onClick()})
 assert.equal(view.root.findByProps({'aria-label':'Notifications 99+, 123 unread'}).props['aria-expanded'],false)
 view.unmount()
})

test('both roles use the bottom profile button for their account', () => {
 for (const admin of [false,true]) {
  assert.equal(navigationForRole(admin).some(([id])=>id==='account'),false)
  let clicks=0
  const view=TestRenderer.create(React.createElement(ProfileButton,{name:'Alex',admin,active:true,onClick:()=>{clicks++}}))
  const button=view.root.findByType('button')
  assert.equal(button.props['aria-label'],`Alex ${admin?'Administrator':'Staff member'} — open account`);assert.equal(button.props['aria-current'],'page')
  assert.match(JSON.stringify(view.toJSON()),admin?/Administrator/:/Staff member/)
  button.props.onClick();assert.equal(clicks,1);view.unmount()
 }
})
test('password visibility controls reveal and hide without changing the value', async () => {
 let view
 await act(async()=>{view=TestRenderer.create(React.createElement(PasswordField,{label:'Current password',name:'password',defaultValue:'example-password',autoComplete:'current-password'}))})
 const input=()=>view.root.findByType('input')
 assert.equal(input().props.type,'password');assert.equal(input().props.defaultValue,'example-password')
 await act(async()=>{view.root.findByProps({'aria-label':'Show current password'}).props.onClick()})
 assert.equal(input().props.type,'text');assert.equal(input().props.defaultValue,'example-password')
 await act(async()=>{view.root.findByProps({'aria-label':'Hide current password'}).props.onClick()})
 assert.equal(input().props.type,'password');view.unmount()
})
test('staff create and edit password fields include show controls', () => {
 const create=render(SimpleForm,{fields:[['password','Temporary password (12+ characters)','password']],submit:()=>{},busy:false})
 const edit=render(EditStaff,{staff:{id:1,name:'Worker',username:'worker',enabled:true},submit:()=>{},busy:false})
 assert.match(create,/type="password"/);assert.match(create,/Show temporary password/)
 assert.match(edit,/type="password"/);assert.match(edit,/Show new password/)
})
test('password update checks confirmation, submits once, and hides cleared fields on success', async () => {
 const previous=globalThis.FormData,calls=[];let input={current_password:'old-password-123',new_password:'new-password-123',confirm_password:'different-password-123'},view
 globalThis.FormData=class {get(key){return input[key]}}
 try {
  await act(async()=>{view=TestRenderer.create(React.createElement(ChangePasswordForm,{submit:async values=>calls.push(values)}))})
  const root=view.root
  assert.equal(root.findAllByType('input').length,3);assert.ok(root.findAllByType('input').every(item=>item.props.type==='password'))
  await act(async()=>{await root.findByType('form').props.onSubmit({preventDefault(){},currentTarget:{}})})
  assert.equal(calls.length,0);assert.match(JSON.stringify(view.toJSON()),/New passwords do not match/)
  input={...input,confirm_password:'new-password-123'}
  await act(async()=>{root.findByProps({'aria-label':'Show new password'}).props.onClick()})
  assert.equal(root.findByProps({'aria-label':'New password'}).props.type,'text')
  await act(async()=>{await root.findByType('form').props.onSubmit({preventDefault(){},currentTarget:{}})})
  assert.equal(calls.length,1);assert.deepEqual(calls[0],input);assert.match(JSON.stringify(view.toJSON()),/Password updated/)
  assert.ok(root.findAllByType('input').every(item=>item.props.type==='password'))
 } finally {if(view)view.unmount();globalThis.FormData=previous}
})

test('password updates prevent duplicate concurrent submissions and allow retry after an error', async () => {
 const previous=globalThis.FormData;let view,calls=0,rejectRequest
 globalThis.FormData=class {get(key){return {current_password:'old-password-123',new_password:'new-password-123',confirm_password:'new-password-123'}[key]}}
 try {
  await act(async()=>{view=TestRenderer.create(React.createElement(ChangePasswordForm,{submit:()=>{calls++;return new Promise((_,reject)=>{rejectRequest=reject})}}))})
  const event={preventDefault(){},currentTarget:{}}
  await act(async()=>{view.root.findByType('form').props.onSubmit(event);view.root.findByType('form').props.onSubmit(event)})
  assert.equal(calls,1)
  await act(async()=>{rejectRequest(new Error('Current password is incorrect'));await Promise.resolve()})
  assert.match(JSON.stringify(view.toJSON()),/Current password is incorrect/)
  await act(async()=>{view.root.findByType('form').props.onSubmit(event)})
  assert.equal(calls,2)
  await act(async()=>{rejectRequest(new Error('Try again'));await Promise.resolve()})
 } finally {if(view)view.unmount();globalThis.FormData=previous}
})

test('check-in retries reuse a key and changed readings use a new key', async () => {
 const calls=[];let view
 await act(async()=>{view=TestRenderer.create(React.createElement(ReadingForm,{mode:'checkin',nozzles:[nozzle],current:null,showReadings:false,busy:false,submit:async (...args)=>{calls.push(args);throw new Error('Connection interrupted')}}))})
 const root=view.root
 await act(async()=>{root.findByType('input').props.onChange({target:{checked:true}})})
 await act(async()=>{readingInputs(root)[0].props.onChange({target:{value:'123.456'}})})
 const formEvent={preventDefault(){}}
 await act(async()=>{await root.findByType('form').props.onSubmit(formEvent)})
 await act(async()=>{await root.findByType('form').props.onSubmit(formEvent)})
 assert.ok(calls[0][1]);assert.equal(calls[0][1],calls[1][1])
 await act(async()=>{readingInputs(root)[0].props.onChange({target:{value:'123.457'}})})
 await act(async()=>{await root.findByType('form').props.onSubmit(formEvent)})
 assert.notEqual(calls[1][1],calls[2][1]);view.unmount()
})

test('meter event retries reuse their key until the event details change', async () => {
 const previous=globalThis.FormData,calls=[];let values={type:'reset',litres:'0',reason:'Meter replaced'},view
 globalThis.FormData=class {get(k){return values[k]}}
 try{
  await act(async()=>{view=TestRenderer.create(React.createElement(MeterEventForm,{nozzles:[nozzle],nozzleId:1,busy:false,submit:async (...args)=>{calls.push(args);throw new Error('Connection interrupted')}}))})
  const event={preventDefault(){},currentTarget:{}}
  await act(async()=>{await view.root.findByType('form').props.onSubmit(event)})
  await act(async()=>{await view.root.findByType('form').props.onSubmit(event)})
  assert.ok(calls[0][1]);assert.equal(calls[0][1],calls[1][1])
  values={...values,reason:'Corrected reason'}
  await act(async()=>{await view.root.findByType('form').props.onSubmit(event)})
  assert.notEqual(calls[1][1],calls[2][1])
 }finally{if(view)view.unmount();globalThis.FormData=previous}
})
test('manager review requests reuse their key after a connection failure', async () => {
 const keys=[];let view
 const submit=async()=>{throw new ApiError({error:'Opening reading does not match',code:'opening_mismatch',nozzle_id:1})}
 const sendReview=async (_value,key)=>{keys.push(key);if(keys.length===1)throw new Error('Connection interrupted')}
 await act(async()=>{view=TestRenderer.create(React.createElement(ReadingForm,{mode:'checkin',nozzles:[nozzle],current:null,showReadings:false,busy:false,submit,sendReview}))})
 const root=view.root
 await act(async()=>{root.findByType('input').props.onChange({target:{checked:true}})})
 await act(async()=>{readingInputs(root)[0].props.onChange({target:{value:'125'}})})
 await act(async()=>{await root.findByType('form').props.onSubmit({preventDefault(){}})})
 await act(async()=>{findButton(root,'Contact manager').props.onClick();await Promise.resolve()})
 await act(async()=>{findButton(root,'Contact manager').props.onClick();await Promise.resolve()})
 assert.equal(keys.length,2);assert.ok(keys[0]);assert.equal(keys[0],keys[1]);view.unmount()
})
