use std::cell::{Cell, RefCell, UnsafeCell};
use std::fmt::Debug;
use std::marker::PhantomPinned;
use std::mem::ManuallyDrop;
use std::ops::{DerefMut, Range};
use std::panic::UnwindSafe;
use std::path::Path;
use std::pin::Pin;
use std::rc::Rc;
use std::sync::Mutex;

struct NoTraits;

// 1. Derives: union Clone without Copy, &mut T Clone, generic derive bounds, Range Ord, array/ref Default.
#[derive(Clone)]
union BadUnionClone {
    a: u8,
}

#[derive(Clone, Copy)]
union OkUnionClone {
    a: u8,
}

#[derive(Clone)]
struct BadMutRefClone<'a, T> {
    r: &'a mut T,
}

#[derive(Copy, Clone)]
struct GenCopy<T>(T);

#[derive(PartialEq, Eq, PartialOrd, Ord)]
struct BadRangeOrd {
    r: Range<usize>,
}

fn require_copy<T: Copy>(_: T) {}
fn require_default<T: Default>(_: T) {}

fn test_derives_and_defaults() {
    let g = GenCopy(NoTraits);
    require_copy(g);
    require_copy(GenCopy(1i32)); // ok
    let _ = <[NoTraits; 35] as Default>::default();
    let _ = <[NoTraits; 0] as Default>::default(); // ok
    require_default(&1usize);
    require_default(&mut 1usize);
    require_default(""); // ok: &str is Default
}

// 2. GAT bounds, trait generic arg bounds, dyn associated type bounds, where-clause WF.
trait MyMarker {}
trait Getter<T: MyMarker> {}
impl Getter<i32> for i32 {}

trait GatCopy {
    type Item<'a>: Copy;
}
impl<T> GatCopy for T {
    type Item<'a> = T;
}

trait GatFn {
    type F<'a>: Fn() -> u32;
}
impl<T> GatFn for T {
    type F<'a> = Self;
}

trait GatArg {
    type P<T: Copy>;
}
impl GatArg for () {
    type P<T: Copy> = ();
}

trait SuperAssoc {
    type Y: Clone;
}
trait SubAssoc: SuperAssoc {}
fn use_sub_assoc<T: SubAssoc + ?Sized>() {}

fn bad_where<T, U>()
where
    T: Getter<U>,
{
}

fn ok_where<T, U: MyMarker>()
where
    T: Getter<U>,
{
}

fn test_gat_and_dyn_assoc() {
    let _: <() as GatArg>::P<String>;
    let _: <() as GatArg>::P<i32>; // ok
    use_sub_assoc::<dyn SubAssoc<Y = str>>();
    use_sub_assoc::<dyn SubAssoc<Y = i32>>(); // ok
}

// 3. Return-position impl Trait (RPIT) and RPITIT bounds.
trait UserTr {}
impl UserTr for i32 {}
impl UserTr for fn() {}

fn bad_rpit_iter() -> impl Iterator<Item = i32> {}
fn ok_rpit_iter() -> impl Iterator<Item = i32> {
    std::iter::empty()
}

fn bad_rpit_user() -> impl UserTr {
    5;
}
fn ok_rpit_user() -> impl UserTr {
    5
}

trait RpititTr {
    fn show() -> impl std::fmt::Display;
}
impl RpititTr for () {
    fn show() -> () {}
}
impl RpititTr for i32 {
    fn show() -> i32 {
        0
    }
}

// 4. dyn Trait coercions, fn items, tuple arity, parameterized user traits.
trait GenTr<T> {
    fn tag(&self) {}
}
struct S;
impl GenTr<u8> for S {}

trait TupTr {}
impl TupTr for (i8,) {}
impl TupTr for (i8, i8, i8) {}
fn need_tup<T: TupTr>(_: T) {}

fn helper_fn() {}

fn test_coercions_and_user_traits() {
    let _: &dyn UserTr = &helper_fn;
    let _: &dyn UserTr = &(helper_fn as fn()); // ok
    let _: Box<dyn GenTr<isize>> = Box::new(S);
    let _: Box<dyn GenTr<u8>> = Box::new(S); // ok
    let _ = "hi" as &dyn std::any::Any;
    let _ = &"hi" as &dyn std::any::Any; // ok
    need_tup((1i8, NoTraits));
    need_tup((1i8,)); // ok
    GenTr::<isize>::tag(&S);
    GenTr::<u8>::tag(&S); // ok
}

// 5. Inherent associated fn and method turbofish / where-clause bounds.
struct Holder<G>(G);
impl<G: UserTr> Holder<G> {
    fn new(g: G) -> Self {
        Holder(g)
    }
}

trait Query {
    fn query<Q>(self, _: Q);
}
impl Query for i32 {
    fn query<Q>(self, _: Q) {}
}

trait WhereMethod {
    fn go<U>(&self)
    where
        S: GenTr<U>;
}
impl WhereMethod for i32 {
    fn go<U>(&self)
    where
        S: GenTr<U>,
    {
    }
}

fn test_assoc_and_method_bounds() {
    let _ = Holder::new(NoTraits);
    let _ = Holder::new(1i32); // ok
    1i32.query::<dyn ToString>(todo!());
    1i32.go::<isize>();
    1i32.go::<u8>(); // ok
}

// 6. Auto traits: Send, Sync, Unpin, UnwindSafe / RefUnwindSafe.
fn is_send<T: Send>(_: T) {}
fn is_sync<T: Sync>(_: T) {}
fn is_unpin<T: Unpin>(_: T) {}
fn is_unwind<T: UnwindSafe + ?Sized>() {}

trait SendSuper: Send {}
impl<T: Sync> SendSuper for T {}

trait OkSendSuper: Send {}
impl<T: Send> OkSendSuper for T {}

fn test_auto_traits<T>(x: T, y: T, apit: impl Sync) {
    is_send(x);
    is_send(apit);
    is_unpin(y);
    is_unpin(PhantomPinned);
    is_unpin(&PhantomPinned); // ok
    is_unpin(Box::new(PhantomPinned)); // ok
    let mut pinned = PhantomPinned;
    let _ = Pin::new(&mut pinned);
    let mut unpinned = 0i32;
    let _ = Pin::new(&mut unpinned); // ok
    is_unwind::<&mut i32>();
    is_unwind::<Rc<RefCell<i32>>>();
    is_unwind::<*const UnsafeCell<i32>>();
    is_unwind::<Cell<i32>>(); // ok
    is_unwind::<Mutex<RefCell<i32>>>(); // ok
    let c = Cell::new(1);
    is_send(format_args!("{:?}", c));
    let m = Mutex::new(Cell::new(0i32));
    is_sync(m.lock().unwrap());
    let m_ok = Mutex::new(0i32);
    is_sync(m_ok.lock().unwrap()); // ok
}

// 7. Sized checks: union ManuallyDrop<?Sized>, packed ?Sized tail, APIT/RPIT ?Sized, closure arg, slice rest pat, implSized.
union BadUnsizedUnion<T: ?Sized> {
    v: ManuallyDrop<T>,
}

#[repr(packed)]
struct BadPackedTail<T: ?Sized> {
    data: T,
}

#[repr(packed)]
struct OkPackedSlice {
    a: u8,
    d: [u32],
}

fn bad_apit_unsized(_: impl ?Sized) {}
fn ok_apit_unsized(_: &(impl ?Sized)) {}
fn bad_rpit_unsized() -> impl ?Sized {
    ()
}

trait NeedsSizedArg<A> {}
impl<A: ?Sized> NeedsSizedArg<A> for () {}

fn test_sized() {
    let _ = |f: dyn Fn()| f();
    let b: Box<[NoTraits]> = Box::new([NoTraits]);
    match *b {
        [a @ ..] => {
            let _ = a;
        }
    }
    match *b {
        [ref a @ ..] => {
            let _ = a;
        }
    }
}

// 8. Iterator, Future, Try, dbg!, Debug/Display, Index, unsafe fn, collect, RangePat, From/Into, DerefMut.
unsafe fn unsafe_fn(_: i32) -> i32 {
    0
}
fn safe_fn(_: i32) -> i32 {
    0
}
fn call_fn<F: Fn(i32) -> i32>(_: F) {}
fn need_into_str<'a, T: Into<&'a str>>(_: T) {}
fn need_into_string<T: Into<String>>(_: T) {}
fn need_deref_mut(_: impl DerefMut) {}

async fn async_unit() {}
async fn test_async_try_await() -> Result<(), ()> {
    async_unit()?;
    42.await;
    Ok(())
}

fn test_misc_std_traits(t: impl Sized, ok_dbg: impl Debug) {
    for _ in helper_fn {}
    let v = vec![1, 2, 3];
    for _ in &v.iter() {}
    for _ in v.iter() {} // ok
    let _ = dbg!(NoTraits);
    let _ = dbg!(42); // ok
    println!("{}", Path::new("/tmp"));
    println!("{:?}", Path::new("/tmp")); // ok
    println!("{:?}", t);
    println!("{:?}", ok_dbg); // ok
    let arr = [true, false];
    let idx = 0usize;
    let _ = arr[&idx];
    let _ = arr[idx]; // ok
    call_fn(unsafe_fn);
    call_fn(safe_fn); // ok
    let _: [i32; 3] = [1, 2, 3].into_iter().collect();
    let fs: &[f64] = &[1.0];
    let _: Vec<f64> = fs.iter().collect();
    let _: Vec<&f64> = fs.iter().collect(); // ok
    match 0u8 {
        -1..=2 => {}
        _ => {}
    }
    need_into_str(String::new());
    need_into_string(&String::new()); // ok
    let x = 0i32;
    need_deref_mut(Pin::new(&x));
    let mut y = 0i32;
    need_deref_mut(Pin::new(&mut y)); // ok
}

fn main() {}
