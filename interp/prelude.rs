// Parts of the Rust standard library implemented in Rust and interpreted by
// gorust. Runtime-native types (Vec, String, HashMap, ...) and functions are
// installed into these modules by the Go runtime.

macro_rules! pin {
    ($e:expr) => {
        unsafe { $crate::pin::Pin::new_unchecked(&mut { $e }) }
    };
}

// std::task::ready! (named only through its path or an import).
macro_rules! ready {
    ($e:expr $(,)?) => {
        match $e {
            $crate::task::Poll::Ready(t) => t,
            $crate::task::Poll::Pending => {
                return $crate::task::Poll::Pending;
            }
        }
    };
}

macro_rules! is_x86_feature_detected {
    ($f:tt) => {
        $crate::arch::__gorust_x86_feature($f)
    };
}

pub mod task {
    #[derive(Copy, Clone, Debug, PartialEq, Eq, PartialOrd, Ord, Hash)]
    pub enum Poll<T> {
        Ready(T),
        Pending,
    }
    impl<T> Poll<T> {
        pub fn is_ready(&self) -> bool {
            matches!(self, Poll::Ready(_))
        }
        pub fn is_pending(&self) -> bool {
            !self.is_ready()
        }
        pub fn map<U, F: FnOnce(T) -> U>(self, f: F) -> Poll<U> {
            match self {
                Poll::Ready(t) => Poll::Ready(f(t)),
                Poll::Pending => Poll::Pending,
            }
        }
    }
    // A waker is a data pointer and a vtable of the four operations
    // (std::task::RawWaker): executors (tokio) build their own.
    #[derive(Copy, Clone, Debug, PartialEq)]
    pub struct RawWakerVTable {
        clone: unsafe fn(*const ()) -> RawWaker,
        wake: unsafe fn(*const ()),
        wake_by_ref: unsafe fn(*const ()),
        drop: unsafe fn(*const ()),
    }
    impl RawWakerVTable {
        pub const fn new(
            clone: unsafe fn(*const ()) -> RawWaker,
            wake: unsafe fn(*const ()),
            wake_by_ref: unsafe fn(*const ()),
            drop: unsafe fn(*const ()),
        ) -> RawWakerVTable {
            RawWakerVTable { clone, wake, wake_by_ref, drop }
        }
    }
    #[derive(Debug, PartialEq)]
    pub struct RawWaker {
        data: *const (),
        vtable: &'static RawWakerVTable,
    }
    impl RawWaker {
        pub const fn new(data: *const (), vtable: &'static RawWakerVTable) -> RawWaker {
            RawWaker { data, vtable }
        }
        pub fn data(&self) -> *const () {
            self.data
        }
        pub fn vtable(&self) -> &'static RawWakerVTable {
            self.vtable
        }
    }
    unsafe fn noop_clone(_p: *const ()) -> RawWaker {
        RawWaker::new(crate::ptr::null(), &NOOP_VTABLE)
    }
    unsafe fn noop_op(_p: *const ()) {}
    static NOOP_VTABLE: RawWakerVTable = RawWakerVTable::new(noop_clone, noop_op, noop_op, noop_op);
    static NOOP_WAKER: Waker = Waker { waker: RawWaker { data: crate::ptr::null(), vtable: &NOOP_VTABLE } };

    pub struct Waker {
        waker: RawWaker,
    }
    impl Waker {
        pub const unsafe fn from_raw(waker: RawWaker) -> Waker {
            Waker { waker }
        }
        pub const unsafe fn new(data: *const (), vtable: &'static RawWakerVTable) -> Waker {
            Waker { waker: RawWaker { data, vtable } }
        }
        pub fn noop() -> &'static Waker {
            &NOOP_WAKER
        }
        pub fn wake(self) {
            let w = crate::mem::ManuallyDrop::new(self);
            unsafe { (w.waker.vtable.wake)(w.waker.data) }
        }
        pub fn wake_by_ref(&self) {
            unsafe { (self.waker.vtable.wake_by_ref)(self.waker.data) }
        }
        pub fn will_wake(&self, other: &Waker) -> bool {
            self.waker.data == other.waker.data && crate::ptr::eq(self.waker.vtable, other.waker.vtable)
        }
        pub fn data(&self) -> *const () {
            self.waker.data
        }
        pub fn vtable(&self) -> &'static RawWakerVTable {
            self.waker.vtable
        }
    }
    impl Clone for Waker {
        fn clone(&self) -> Waker {
            Waker { waker: unsafe { (self.waker.vtable.clone)(self.waker.data) } }
        }
    }
    impl Drop for Waker {
        fn drop(&mut self) {
            unsafe { (self.waker.vtable.drop)(self.waker.data) }
        }
    }
    impl crate::fmt::Debug for Waker {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            f.debug_struct("Waker")
                .field("data", &self.waker.data)
                .field("vtable", &(self.waker.vtable as *const RawWakerVTable))
                .finish()
        }
    }
    pub trait Wake {
        fn wake(self: crate::sync::Arc<Self>);
        fn wake_by_ref(self: &crate::sync::Arc<Self>) {
            self.clone().wake();
        }
    }
    // `Waker::from(arc)`: the data is a boxed clone of the Arc (each waker
    // owns one), the vtable leaked per waker.
    unsafe fn arc_clone<W: Wake + Send + Sync + 'static>(p: *const ()) -> RawWaker {
        let a: &crate::sync::Arc<W> = unsafe { &*(p as *const crate::sync::Arc<W>) };
        arc_raw_waker(a.clone())
    }
    unsafe fn arc_wake<W: Wake + Send + Sync + 'static>(p: *const ()) {
        let a: crate::boxed::Box<crate::sync::Arc<W>> = unsafe { crate::boxed::Box::from_raw(p as *mut crate::sync::Arc<W>) };
        W::wake(*a);
    }
    unsafe fn arc_wake_by_ref<W: Wake + Send + Sync + 'static>(p: *const ()) {
        let a: &crate::sync::Arc<W> = unsafe { &*(p as *const crate::sync::Arc<W>) };
        W::wake_by_ref(a);
    }
    unsafe fn arc_drop<W: Wake + Send + Sync + 'static>(p: *const ()) {
        let a: crate::boxed::Box<crate::sync::Arc<W>> = unsafe { crate::boxed::Box::from_raw(p as *mut crate::sync::Arc<W>) };
        drop(a);
    }
    fn arc_raw_waker<W: Wake + Send + Sync + 'static>(a: crate::sync::Arc<W>) -> RawWaker {
        let vt: &'static RawWakerVTable = crate::boxed::Box::leak(crate::boxed::Box::new(RawWakerVTable::new(
            arc_clone::<W>,
            arc_wake::<W>,
            arc_wake_by_ref::<W>,
            arc_drop::<W>,
        )));
        let p = crate::boxed::Box::into_raw(crate::boxed::Box::new(a)) as *const ();
        RawWaker::new(p, vt)
    }
    impl<W: Wake + Send + Sync + 'static> From<crate::sync::Arc<W>> for Waker {
        fn from(w: crate::sync::Arc<W>) -> Waker {
            Waker { waker: arc_raw_waker(w) }
        }
    }
    #[derive(Debug)]
    pub struct Context<'a> {
        waker: &'a Waker,
    }
    impl<'a> Context<'a> {
        pub fn from_waker(waker: &'a Waker) -> Context<'a> {
            Context { waker }
        }
        pub fn waker(&self) -> &'a Waker {
            self.waker
        }
    }
}

pub mod future {
    pub trait Future {
        type Output;
        fn poll(
            self: crate::pin::Pin<&mut Self>,
            cx: &mut crate::task::Context<'_>,
        ) -> crate::task::Poll<Self::Output>;
    }
    pub trait IntoFuture {
        type Output;
        type IntoFuture: Future<Output = Self::Output>;
        fn into_future(self) -> Self::IntoFuture;
    }
    impl<F: Future> IntoFuture for F {
        type Output = F::Output;
        type IntoFuture = F;
        fn into_future(self) -> F {
            self
        }
    }

    pub struct Ready<T>(Option<T>);
    impl<T> Future for Ready<T> {
        type Output = T;
        fn poll(
            self: crate::pin::Pin<&mut Self>,
            _cx: &mut crate::task::Context<'_>,
        ) -> crate::task::Poll<T> {
            crate::task::Poll::Ready(self.0.take().expect("`Ready` polled after completion"))
        }
    }
    pub fn ready<T>(t: T) -> Ready<T> {
        Ready(Some(t))
    }

    pub struct Pending<T>(crate::marker::PhantomData<T>);
    impl<T> Future for Pending<T> {
        type Output = T;
        fn poll(
            self: crate::pin::Pin<&mut Self>,
            _cx: &mut crate::task::Context<'_>,
        ) -> crate::task::Poll<T> {
            crate::task::Poll::Pending
        }
    }
    pub fn pending<T>() -> Pending<T> {
        Pending(crate::marker::PhantomData)
    }

    pub struct PollFn<F>(F);
    impl<T, F: FnMut(&mut crate::task::Context<'_>) -> crate::task::Poll<T>> Future for PollFn<F> {
        type Output = T;
        fn poll(
            self: crate::pin::Pin<&mut Self>,
            cx: &mut crate::task::Context<'_>,
        ) -> crate::task::Poll<T> {
            (self.0)(cx)
        }
    }
    pub fn poll_fn<T, F: FnMut(&mut crate::task::Context<'_>) -> crate::task::Poll<T>>(f: F) -> PollFn<F> {
        PollFn(f)
    }

    // Used by `.await` on user-defined futures: polls once with a no-op waker.
    #[doc(hidden)]
    pub fn __gorust_poll<F: Future>(f: &mut F) -> crate::task::Poll<F::Output> {
        let mut cx = crate::task::Context::from_waker(crate::task::Waker::noop());
        f.poll(&mut cx)
    }
}

pub mod marker {
    pub trait Copy: Clone {}
    pub trait Send {}
    pub trait Sync {}
    pub trait Sized {}
    pub trait Unpin {}
    pub trait Unsize<T> {}

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Default)]
    pub struct PhantomData<T: ?Sized>;

    impl<T: ?Sized> crate::fmt::Debug for PhantomData<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            write!(f, "PhantomData<{}>", crate::any::type_name::<T>())
        }
    }

    pub struct PhantomPinned;
}

pub mod clone {
    pub trait Clone {
        fn clone(&self) -> Self;
        fn clone_from(&mut self, source: &Self) {
            *self = source.clone()
        }
    }
}

pub mod default {
    pub trait Default {
        fn default() -> Self;
    }
}

pub mod any {
    pub trait Any {}
}

pub mod cmp {
    pub trait PartialEq<Rhs = Self> {
        fn eq(&self, other: &Rhs) -> bool;
        fn ne(&self, other: &Rhs) -> bool {
            !self.eq(other)
        }
    }

    pub trait Eq: PartialEq {}

    pub trait PartialOrd<Rhs = Self>: PartialEq<Rhs> {
        fn partial_cmp(&self, other: &Rhs) -> Option<Ordering>;
        fn lt(&self, other: &Rhs) -> bool {
            matches!(self.partial_cmp(other), Some(Ordering::Less))
        }
        fn le(&self, other: &Rhs) -> bool {
            matches!(self.partial_cmp(other), Some(Ordering::Less | Ordering::Equal))
        }
        fn gt(&self, other: &Rhs) -> bool {
            matches!(self.partial_cmp(other), Some(Ordering::Greater))
        }
        fn ge(&self, other: &Rhs) -> bool {
            matches!(self.partial_cmp(other), Some(Ordering::Greater | Ordering::Equal))
        }
    }

    pub trait Ord: Eq + PartialOrd {
        fn cmp(&self, other: &Self) -> Ordering;
        fn max(self, other: Self) -> Self {
            if other.cmp(&self) == Ordering::Less { self } else { other }
        }
        fn min(self, other: Self) -> Self {
            if other.cmp(&self) == Ordering::Less { other } else { self }
        }
        fn clamp(self, min: Self, max: Self) -> Self {
            if self.cmp(&min) == Ordering::Less {
                min
            } else if self.cmp(&max) == Ordering::Greater {
                max
            } else {
                self
            }
        }
    }

    #[derive(Clone, Copy, PartialEq, Eq, Debug, Hash)]
    pub enum Ordering {
        Less = -1,
        Equal = 0,
        Greater = 1,
    }

    impl Ordering {
        pub fn reverse(self) -> Ordering {
            match self {
                Ordering::Less => Ordering::Greater,
                Ordering::Equal => Ordering::Equal,
                Ordering::Greater => Ordering::Less,
            }
        }
        pub fn then(self, other: Ordering) -> Ordering {
            match self {
                Ordering::Equal => other,
                _ => self,
            }
        }
        pub fn then_with<F: FnOnce() -> Ordering>(self, f: F) -> Ordering {
            match self {
                Ordering::Equal => f(),
                _ => self,
            }
        }
        pub fn is_eq(self) -> bool { matches!(self, Ordering::Equal) }
        pub fn is_ne(self) -> bool { !matches!(self, Ordering::Equal) }
        pub fn is_lt(self) -> bool { matches!(self, Ordering::Less) }
        pub fn is_gt(self) -> bool { matches!(self, Ordering::Greater) }
        pub fn is_le(self) -> bool { !matches!(self, Ordering::Greater) }
        pub fn is_ge(self) -> bool { !matches!(self, Ordering::Less) }
    }

    impl PartialOrd for Ordering {
        fn partial_cmp(&self, other: &Ordering) -> Option<Ordering> {
            (*self as i32).partial_cmp(&(*other as i32))
        }
    }

    impl Ord for Ordering {
        fn cmp(&self, other: &Ordering) -> Ordering {
            (*self as i32).cmp(&(*other as i32))
        }
    }

    #[derive(PartialEq, Eq, Debug, Copy, Clone, Default, Hash)]
    pub struct Reverse<T>(pub T);

    impl<T: PartialOrd> PartialOrd for Reverse<T> {
        fn partial_cmp(&self, other: &Reverse<T>) -> Option<Ordering> {
            other.0.partial_cmp(&self.0)
        }
    }

    impl<T: Ord> Ord for Reverse<T> {
        fn cmp(&self, other: &Reverse<T>) -> Ordering {
            other.0.cmp(&self.0)
        }
    }
}

pub mod option {
    use crate::cmp::Ordering;

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Debug, Hash)]
    pub enum Option<T> {
        None,
        Some(T),
    }

    pub use self::Option::None;
    pub use self::Option::Some;

    impl<T> Option<T> {
        pub fn is_some(&self) -> bool {
            match self {
                Some(_) => true,
                None => false,
            }
        }
        pub fn is_none(&self) -> bool {
            match self {
                Some(_) => false,
                None => true,
            }
        }
        pub fn is_some_and(self, f: impl FnOnce(T) -> bool) -> bool {
            match self {
                Some(x) => f(x),
                None => false,
            }
        }
        pub fn is_none_or(self, f: impl FnOnce(T) -> bool) -> bool {
            match self {
                Some(x) => f(x),
                None => true,
            }
        }
        pub fn unwrap(self) -> T {
            match self {
                Some(x) => x,
                None => panic!("called `Option::unwrap()` on a `None` value"),
            }
        }
        pub fn expect(self, msg: &str) -> T {
            match self {
                Some(x) => x,
                None => panic!("{}", msg),
            }
        }
        pub unsafe fn unwrap_unchecked(self) -> T {
            self.unwrap()
        }
        pub fn unwrap_or(self, default: T) -> T {
            match self {
                Some(x) => x,
                None => default,
            }
        }
        pub fn unwrap_or_else<F: FnOnce() -> T>(self, f: F) -> T {
            match self {
                Some(x) => x,
                None => f(),
            }
        }
        pub fn unwrap_or_default(self) -> T where T: Default {
            match self {
                Some(x) => x,
                None => T::default(),
            }
        }
        pub fn map<U, F: FnOnce(T) -> U>(self, f: F) -> Option<U> {
            match self {
                Some(x) => Some(f(x)),
                None => None,
            }
        }
        pub fn inspect<F: FnOnce(&T)>(self, f: F) -> Option<T> {
            if let Some(x) = &self {
                f(x);
            }
            self
        }
        pub fn map_or<U, F: FnOnce(T) -> U>(self, default: U, f: F) -> U {
            match self {
                Some(x) => f(x),
                None => default,
            }
        }
        pub fn map_or_else<U, D: FnOnce() -> U, F: FnOnce(T) -> U>(self, default: D, f: F) -> U {
            match self {
                Some(x) => f(x),
                None => default(),
            }
        }
        pub fn ok_or<E>(self, err: E) -> Result<T, E> {
            match self {
                Some(x) => Ok(x),
                None => Err(err),
            }
        }
        pub fn ok_or_else<E, F: FnOnce() -> E>(self, err: F) -> Result<T, E> {
            match self {
                Some(x) => Ok(x),
                None => Err(err()),
            }
        }
        pub fn as_ref(&self) -> Option<&T> {
            match self {
                Some(x) => Some(x),
                None => None,
            }
        }
        pub fn as_mut(&mut self) -> Option<&mut T> {
            match self {
                Some(x) => Some(x),
                None => None,
            }
        }
        // `Pin<&mut Option<T>>::as_pin_mut` (Pin is its pointer here).
        pub fn as_pin_mut(&mut self) -> Option<&mut T> {
            match self {
                Some(x) => Some(x),
                None => None,
            }
        }
        pub fn as_pin_ref(&self) -> Option<&T> {
            match self {
                Some(x) => Some(x),
                None => None,
            }
        }
        pub fn as_deref(&self) -> Option<&T> {
            match self {
                Some(x) => Some(&**x),
                None => None,
            }
        }
        pub fn as_deref_mut(&mut self) -> Option<&mut T> {
            match self {
                Some(x) => Some(&mut **x),
                None => None,
            }
        }
        pub fn and<U>(self, optb: Option<U>) -> Option<U> {
            match self {
                Some(_) => optb,
                None => None,
            }
        }
        pub fn and_then<U, F: FnOnce(T) -> Option<U>>(self, f: F) -> Option<U> {
            match self {
                Some(x) => f(x),
                None => None,
            }
        }
        pub fn filter<P: FnOnce(&T) -> bool>(self, predicate: P) -> Option<T> {
            if let Some(x) = self {
                if predicate(&x) {
                    return Some(x);
                }
            }
            None
        }
        pub fn or(self, optb: Option<T>) -> Option<T> {
            match self {
                Some(x) => Some(x),
                None => optb,
            }
        }
        pub fn or_else<F: FnOnce() -> Option<T>>(self, f: F) -> Option<T> {
            match self {
                Some(x) => Some(x),
                None => f(),
            }
        }
        pub fn xor(self, optb: Option<T>) -> Option<T> {
            match (self, optb) {
                (Some(a), None) => Some(a),
                (None, Some(b)) => Some(b),
                _ => None,
            }
        }
        pub fn insert(&mut self, value: T) -> &mut T {
            *self = Some(value);
            match self {
                Some(v) => v,
                None => unreachable!(),
            }
        }
        pub fn get_or_insert(&mut self, value: T) -> &mut T {
            if let None = *self {
                *self = Some(value);
            }
            match self {
                Some(v) => v,
                None => unreachable!(),
            }
        }
        pub fn get_or_insert_with<F: FnOnce() -> T>(&mut self, f: F) -> &mut T {
            if let None = *self {
                *self = Some(f());
            }
            match self {
                Some(v) => v,
                None => unreachable!(),
            }
        }
        pub fn take(&mut self) -> Option<T> {
            crate::mem::replace(self, None)
        }
        pub fn take_if<P: FnOnce(&mut T) -> bool>(&mut self, predicate: P) -> Option<T> {
            let hit = match self {
                Some(v) => predicate(v),
                None => false,
            };
            if hit { self.take() } else { None }
        }
        pub fn replace(&mut self, value: T) -> Option<T> {
            crate::mem::replace(self, Some(value))
        }
        pub fn zip<U>(self, other: Option<U>) -> Option<(T, U)> {
            match (self, other) {
                (Some(a), Some(b)) => Some((a, b)),
                _ => None,
            }
        }
        pub fn unzip<A, B>(self) -> (Option<A>, Option<B>) {
            match self {
                Some((a, b)) => (Some(a), Some(b)),
                None => (None, None),
            }
        }
        pub fn copied(self) -> Option<T> {
            match self {
                Some(x) => Some(*x),
                None => None,
            }
        }
        pub fn cloned(self) -> Option<T> {
            match self {
                Some(x) => Some(x.clone()),
                None => None,
            }
        }
        pub fn flatten(self) -> Option<T> {
            match self {
                Some(inner) => inner,
                None => None,
            }
        }
        pub fn transpose(self) -> Result<Option<T>, T> {
            match self {
                Some(Ok(x)) => Ok(Some(x)),
                Some(Err(e)) => Err(e),
                None => Ok(None),
            }
        }
        pub fn iter(&self) -> crate::option::IntoIter<&T> {
            IntoIter { inner: self.as_ref() }
        }
        pub fn iter_mut(&mut self) -> crate::option::IntoIter<&mut T> {
            IntoIter { inner: self.as_mut() }
        }
        pub fn into_iter(self) -> crate::option::IntoIter<T> {
            IntoIter { inner: self }
        }
        pub fn contains(&self, x: &T) -> bool {
            match self {
                Some(y) => y == x,
                None => false,
            }
        }
    }

    impl<T> Default for Option<T> {
        fn default() -> Option<T> {
            None
        }
    }

    impl<T> From<T> for Option<T> {
        fn from(v: T) -> Option<T> {
            Some(v)
        }
    }

    pub struct IntoIter<T> {
        inner: Option<T>,
    }

    impl<T> Iterator for IntoIter<T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.inner.take()
        }
    }
}

pub mod result {
    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Debug, Hash)]
    pub enum Result<T, E> {
        Ok(T),
        Err(E),
    }

    pub use self::Result::Err;
    pub use self::Result::Ok;

    impl<T, E> Result<T, E> {
        pub fn is_ok(&self) -> bool {
            match self {
                Ok(_) => true,
                Err(_) => false,
            }
        }
        pub fn is_err(&self) -> bool {
            match self {
                Ok(_) => false,
                Err(_) => true,
            }
        }
        pub fn is_ok_and(self, f: impl FnOnce(T) -> bool) -> bool {
            match self {
                Ok(x) => f(x),
                Err(_) => false,
            }
        }
        pub fn is_err_and(self, f: impl FnOnce(E) -> bool) -> bool {
            match self {
                Ok(_) => false,
                Err(e) => f(e),
            }
        }
        pub fn ok(self) -> Option<T> {
            match self {
                Ok(x) => Some(x),
                Err(_) => None,
            }
        }
        pub fn err(self) -> Option<E> {
            match self {
                Ok(_) => None,
                Err(e) => Some(e),
            }
        }
        pub fn unwrap(self) -> T {
            match self {
                Ok(x) => x,
                Err(e) => panic!("called `Result::unwrap()` on an `Err` value: {:?}", e),
            }
        }
        pub fn expect(self, msg: &str) -> T {
            match self {
                Ok(x) => x,
                Err(e) => panic!("{}: {:?}", msg, e),
            }
        }
        pub fn unwrap_err(self) -> E {
            match self {
                Ok(x) => panic!("called `Result::unwrap_err()` on an `Ok` value: {:?}", x),
                Err(e) => e,
            }
        }
        pub fn expect_err(self, msg: &str) -> E {
            match self {
                Ok(x) => panic!("{}: {:?}", msg, x),
                Err(e) => e,
            }
        }
        pub fn unwrap_or(self, default: T) -> T {
            match self {
                Ok(x) => x,
                Err(_) => default,
            }
        }
        pub fn unwrap_or_else<F: FnOnce(E) -> T>(self, f: F) -> T {
            match self {
                Ok(x) => x,
                Err(e) => f(e),
            }
        }
        pub fn unwrap_or_default(self) -> T where T: Default {
            match self {
                Ok(x) => x,
                Err(_) => T::default(),
            }
        }
        pub unsafe fn unwrap_unchecked(self) -> T {
            self.unwrap()
        }
        pub fn map<U, F: FnOnce(T) -> U>(self, f: F) -> Result<U, E> {
            match self {
                Ok(x) => Ok(f(x)),
                Err(e) => Err(e),
            }
        }
        pub fn map_err<F2, O: FnOnce(E) -> F2>(self, op: O) -> Result<T, F2> {
            match self {
                Ok(x) => Ok(x),
                Err(e) => Err(op(e)),
            }
        }
        pub fn map_or<U, F: FnOnce(T) -> U>(self, default: U, f: F) -> U {
            match self {
                Ok(x) => f(x),
                Err(_) => default,
            }
        }
        pub fn map_or_else<U, D: FnOnce(E) -> U, F: FnOnce(T) -> U>(self, default: D, f: F) -> U {
            match self {
                Ok(x) => f(x),
                Err(e) => default(e),
            }
        }
        pub fn inspect<F: FnOnce(&T)>(self, f: F) -> Result<T, E> {
            if let Ok(x) = &self {
                f(x);
            }
            self
        }
        pub fn inspect_err<F: FnOnce(&E)>(self, f: F) -> Result<T, E> {
            if let Err(e) = &self {
                f(e);
            }
            self
        }
        pub fn and<U>(self, res: Result<U, E>) -> Result<U, E> {
            match self {
                Ok(_) => res,
                Err(e) => Err(e),
            }
        }
        pub fn and_then<U, F: FnOnce(T) -> Result<U, E>>(self, op: F) -> Result<U, E> {
            match self {
                Ok(x) => op(x),
                Err(e) => Err(e),
            }
        }
        pub fn or<F2>(self, res: Result<T, F2>) -> Result<T, F2> {
            match self {
                Ok(x) => Ok(x),
                Err(_) => res,
            }
        }
        pub fn or_else<F2, O: FnOnce(E) -> Result<T, F2>>(self, op: O) -> Result<T, F2> {
            match self {
                Ok(x) => Ok(x),
                Err(e) => op(e),
            }
        }
        pub fn as_ref(&self) -> Result<&T, &E> {
            match self {
                Ok(x) => Ok(x),
                Err(e) => Err(e),
            }
        }
        pub fn as_mut(&mut self) -> Result<&mut T, &mut E> {
            match self {
                Ok(x) => Ok(x),
                Err(e) => Err(e),
            }
        }
        pub fn as_deref(&self) -> Result<&T, &E> {
            match self {
                Ok(x) => Ok(&**x),
                Err(e) => Err(e),
            }
        }
        pub fn copied(self) -> Result<T, E> {
            match self {
                Ok(x) => Ok(*x),
                Err(e) => Err(e),
            }
        }
        pub fn cloned(self) -> Result<T, E> {
            match self {
                Ok(x) => Ok(x.clone()),
                Err(e) => Err(e),
            }
        }
        pub fn flatten(self) -> Result<T, E> {
            match self {
                Ok(inner) => inner,
                Err(e) => Err(e),
            }
        }
        pub fn transpose(self) -> Option<Result<T, E>> {
            match self {
                Ok(Some(x)) => Some(Ok(x)),
                Ok(None) => None,
                Err(e) => Some(Err(e)),
            }
        }
        pub fn iter(&self) -> crate::option::IntoIter<&T> {
            self.as_ref().ok().into_iter()
        }
        pub fn into_iter(self) -> crate::option::IntoIter<T> {
            self.ok().into_iter()
        }
    }
}

pub mod ops {
    pub trait Add<Rhs = Self> { type Output; fn add(self, rhs: Rhs) -> Self::Output; }
    pub trait Sub<Rhs = Self> { type Output; fn sub(self, rhs: Rhs) -> Self::Output; }
    pub trait Mul<Rhs = Self> { type Output; fn mul(self, rhs: Rhs) -> Self::Output; }
    pub trait Div<Rhs = Self> { type Output; fn div(self, rhs: Rhs) -> Self::Output; }
    pub trait Rem<Rhs = Self> { type Output; fn rem(self, rhs: Rhs) -> Self::Output; }
    pub trait Neg { type Output; fn neg(self) -> Self::Output; }
    pub trait Not { type Output; fn not(self) -> Self::Output; }
    pub trait BitAnd<Rhs = Self> { type Output; fn bitand(self, rhs: Rhs) -> Self::Output; }
    pub trait BitOr<Rhs = Self> { type Output; fn bitor(self, rhs: Rhs) -> Self::Output; }
    pub trait BitXor<Rhs = Self> { type Output; fn bitxor(self, rhs: Rhs) -> Self::Output; }
    pub trait Shl<Rhs = Self> { type Output; fn shl(self, rhs: Rhs) -> Self::Output; }
    pub trait Shr<Rhs = Self> { type Output; fn shr(self, rhs: Rhs) -> Self::Output; }
    pub trait AddAssign<Rhs = Self> { fn add_assign(&mut self, rhs: Rhs); }
    pub trait SubAssign<Rhs = Self> { fn sub_assign(&mut self, rhs: Rhs); }
    pub trait MulAssign<Rhs = Self> { fn mul_assign(&mut self, rhs: Rhs); }
    pub trait DivAssign<Rhs = Self> { fn div_assign(&mut self, rhs: Rhs); }
    pub trait RemAssign<Rhs = Self> { fn rem_assign(&mut self, rhs: Rhs); }
    pub trait BitAndAssign<Rhs = Self> { fn bitand_assign(&mut self, rhs: Rhs); }
    pub trait BitOrAssign<Rhs = Self> { fn bitor_assign(&mut self, rhs: Rhs); }
    pub trait BitXorAssign<Rhs = Self> { fn bitxor_assign(&mut self, rhs: Rhs); }
    pub trait ShlAssign<Rhs = Self> { fn shl_assign(&mut self, rhs: Rhs); }
    pub trait ShrAssign<Rhs = Self> { fn shr_assign(&mut self, rhs: Rhs); }
    pub trait Index<Idx> { type Output; #[track_caller] fn index(&self, index: Idx) -> &Self::Output; }
    pub trait IndexMut<Idx>: Index<Idx> { #[track_caller] fn index_mut(&mut self, index: Idx) -> &mut Self::Output; }
    pub trait Deref { type Target; fn deref(&self) -> &Self::Target; }
    pub trait DerefMut: Deref { fn deref_mut(&mut self) -> &mut Self::Target; }
    pub trait Drop { fn drop(&mut self); }
    pub trait Fn<Args> {}
    pub trait FnMut<Args> {}
    pub trait FnOnce<Args> {}
    pub trait RangeBounds<T: ?Sized> {
        fn start_bound(&self) -> Bound<&T>;
        fn end_bound(&self) -> Bound<&T>;
        fn contains<U>(&self, item: &U) -> bool
        where
            T: crate::cmp::PartialOrd<U>,
            U: ?Sized + crate::cmp::PartialOrd<T>,
        {
            (match self.start_bound() {
                Bound::Included(start) => start <= item,
                Bound::Excluded(start) => start < item,
                Bound::Unbounded => true,
            }) && (match self.end_bound() {
                Bound::Included(end) => item <= end,
                Bound::Excluded(end) => item < end,
                Bound::Unbounded => true,
            })
        }
    }

    #[derive(Clone, PartialEq, Eq, Hash, Default)]
    pub struct Range<Idx> {
        pub start: Idx,
        pub end: Idx,
    }
    #[derive(Clone, PartialEq, Eq, Hash)]
    pub struct RangeInclusive<Idx> {
        pub start: Idx,
        pub end: Idx,
        pub exhausted: bool,
    }
    impl<Idx> RangeInclusive<Idx> {
        pub const fn new(start: Idx, end: Idx) -> Self {
            Self { start, end, exhausted: false }
        }
    }
    #[derive(Clone, PartialEq, Eq, Hash)]
    pub struct RangeFrom<Idx> {
        pub start: Idx,
    }
    #[derive(Clone, Copy, PartialEq, Eq, Hash)]
    pub struct RangeTo<Idx> {
        pub end: Idx,
    }
    #[derive(Clone, Copy, PartialEq, Eq, Hash)]
    pub struct RangeToInclusive<Idx> {
        pub end: Idx,
    }
    #[derive(Clone, Copy, PartialEq, Eq, Hash, Default)]
    pub struct RangeFull;

    #[derive(Clone, Copy, PartialEq, Eq, Debug, Hash)]
    pub enum ControlFlow<B, C = ()> {
        Continue(C),
        Break(B),
    }

    #[derive(Clone, Copy, PartialEq, Eq, Debug, Hash)]
    pub enum Bound<T> {
        Included(T),
        Excluded(T),
        Unbounded,
    }

    impl<T> Bound<T> {
        pub fn as_ref(&self) -> Bound<&T> {
            match self {
                Bound::Included(x) => Bound::Included(x),
                Bound::Excluded(x) => Bound::Excluded(x),
                Bound::Unbounded => Bound::Unbounded,
            }
        }
        pub fn as_mut(&mut self) -> Bound<&mut T> {
            match self {
                Bound::Included(x) => Bound::Included(x),
                Bound::Excluded(x) => Bound::Excluded(x),
                Bound::Unbounded => Bound::Unbounded,
            }
        }
        pub fn map<U, F: FnOnce(T) -> U>(self, f: F) -> Bound<U> {
            match self {
                Bound::Included(x) => Bound::Included(f(x)),
                Bound::Excluded(x) => Bound::Excluded(f(x)),
                Bound::Unbounded => Bound::Unbounded,
            }
        }
    }

    impl<T: Clone> Bound<&T> {
        pub fn cloned(self) -> Bound<T> {
            match self {
                Bound::Included(x) => Bound::Included(x.clone()),
                Bound::Excluded(x) => Bound::Excluded(x.clone()),
                Bound::Unbounded => Bound::Unbounded,
            }
        }
    }

    impl<T: Copy> Bound<&T> {
        pub fn copied(self) -> Bound<T> {
            match self {
                Bound::Included(&x) => Bound::Included(x),
                Bound::Excluded(&x) => Bound::Excluded(x),
                Bound::Unbounded => Bound::Unbounded,
            }
        }
    }

    impl<T> RangeBounds<T> for Range<T> {
        fn start_bound(&self) -> Bound<&T> { Bound::Included(&self.start) }
        fn end_bound(&self) -> Bound<&T> { Bound::Excluded(&self.end) }
    }
    impl<T> RangeBounds<T> for RangeFrom<T> {
        fn start_bound(&self) -> Bound<&T> { Bound::Included(&self.start) }
        fn end_bound(&self) -> Bound<&T> { Bound::Unbounded }
    }
    impl<T> RangeBounds<T> for RangeTo<T> {
        fn start_bound(&self) -> Bound<&T> { Bound::Unbounded }
        fn end_bound(&self) -> Bound<&T> { Bound::Excluded(&self.end) }
    }
    impl<T: ?Sized> RangeBounds<T> for RangeFull {
        fn start_bound(&self) -> Bound<&T> { Bound::Unbounded }
        fn end_bound(&self) -> Bound<&T> { Bound::Unbounded }
    }
    impl<T> RangeBounds<T> for RangeInclusive<T> {
        fn start_bound(&self) -> Bound<&T> { Bound::Included(&self.start) }
        fn end_bound(&self) -> Bound<&T> {
            if self.exhausted {
                Bound::Excluded(&self.start)
            } else {
                Bound::Included(&self.end)
            }
        }
    }
    impl<T> RangeBounds<T> for RangeToInclusive<T> {
        fn start_bound(&self) -> Bound<&T> { Bound::Unbounded }
        fn end_bound(&self) -> Bound<&T> { Bound::Included(&self.end) }
    }
    impl<Idx: PartialOrd<Idx>> Range<Idx> {
        pub fn is_empty(&self) -> bool {
            !(self.start < self.end)
        }
    }
    impl<Idx: PartialOrd<Idx>> RangeInclusive<Idx> {
        pub fn is_empty(&self) -> bool {
            self.exhausted || !(self.start <= self.end)
        }
    }
    impl<T> RangeBounds<T> for (Bound<T>, Bound<T>) {
        fn start_bound(&self) -> Bound<&T> { self.0.as_ref() }
        fn end_bound(&self) -> Bound<&T> { self.1.as_ref() }
    }
    impl<'a, T: ?Sized + 'a> RangeBounds<T> for (Bound<&'a T>, Bound<&'a T>) {
        fn start_bound(&self) -> Bound<&T> { self.0 }
        fn end_bound(&self) -> Bound<&T> { self.1 }
    }
}

pub mod fmt {
    pub trait Display { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait Debug { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait LowerHex { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait UpperHex { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait Octal { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait Binary { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait LowerExp { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait UpperExp { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait Pointer { fn fmt(&self, f: &mut Formatter) -> Result; }
    pub trait Write {
        fn write_str(&mut self, s: &str) -> Result;
    }

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Debug, Hash, Default)]
    pub struct Error;

    impl Display for Error {
        fn fmt(&self, f: &mut Formatter) -> Result {
            f.write_str("an error occurred when formatting an argument")
        }
    }

    pub type Result = crate::result::Result<(), Error>;

    #[derive(Clone, Copy, PartialEq, Eq, Debug)]
    pub enum Alignment {
        Left,
        Right,
        Center,
    }
}

pub mod convert {
    pub trait From<T> { fn from(value: T) -> Self; }
    pub trait Into<T> { fn into(self) -> T; }
    pub trait TryFrom<T> { type Error; fn try_from(value: T) -> Result<Self, Self::Error>; }
    pub trait TryInto<T> { type Error; fn try_into(self) -> Result<T, Self::Error>; }
    pub trait AsRef<T> { fn as_ref(&self) -> &T; }
    pub trait AsMut<T> { fn as_mut(&mut self) -> &mut T; }

    #[derive(Clone, Copy, PartialEq, Eq, Debug)]
    pub enum Infallible {}

    pub fn identity<T>(x: T) -> T {
        x
    }
}

pub mod borrow {
    pub trait Borrow<T> { fn borrow(&self) -> &T; }
    pub trait BorrowMut<T> { fn borrow_mut(&mut self) -> &mut T; }
    pub trait ToOwned { type Owned; fn to_owned(&self) -> Self::Owned; }

    pub enum Cow<'a, B: ?Sized + 'a> {
        Borrowed(&'a B),
        Owned(<B as ToOwned>::Owned),
    }

    pub use self::Cow::{Borrowed, Owned};

    impl<'a, B: ?Sized + ToOwned> Cow<'a, B> {
        pub fn into_owned(self) -> <B as ToOwned>::Owned {
            match self {
                Cow::Borrowed(b) => b.to_owned(),
                Cow::Owned(o) => o,
            }
        }
        pub fn to_mut(&mut self) -> &mut <B as ToOwned>::Owned {
            if let Cow::Borrowed(b) = *self {
                *self = Cow::Owned(b.to_owned());
            }
            match self {
                Cow::Owned(o) => o,
                Cow::Borrowed(_) => unreachable!(),
            }
        }
        pub fn is_borrowed(&self) -> bool {
            matches!(self, Cow::Borrowed(_))
        }
        pub fn is_owned(&self) -> bool {
            matches!(self, Cow::Owned(_))
        }
    }

    impl<'a, B: ?Sized + ToOwned> crate::ops::Deref for Cow<'a, B> {
        type Target = B;
        fn deref(&self) -> &B {
            match self {
                Cow::Borrowed(b) => b,
                Cow::Owned(o) => o,
            }
        }
    }

    impl<'a, B: ?Sized + ToOwned> Clone for Cow<'a, B> {
        fn clone(&self) -> Self {
            match self {
                Cow::Borrowed(b) => Cow::Borrowed(b),
                Cow::Owned(o) => Cow::Owned(o.clone()),
            }
        }
    }

    impl<'a, B: ?Sized + ToOwned> crate::fmt::Display for Cow<'a, B> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            match self {
                Cow::Borrowed(b) => crate::fmt::Display::fmt(b, f),
                Cow::Owned(o) => crate::fmt::Display::fmt(o, f),
            }
        }
    }

    impl<'a, B: ?Sized + ToOwned> crate::fmt::Debug for Cow<'a, B> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            match self {
                Cow::Borrowed(b) => crate::fmt::Debug::fmt(b, f),
                Cow::Owned(o) => crate::fmt::Debug::fmt(o, f),
            }
        }
    }

    impl<'a, 'b, B: ?Sized + ToOwned, C: ?Sized + ToOwned> PartialEq<Cow<'b, C>> for Cow<'a, B> {
        fn eq(&self, other: &Cow<'b, C>) -> bool {
            **self == **other
        }
    }

    impl<'a, 'b> PartialEq<&'b str> for Cow<'a, str> {
        fn eq(&self, other: &&'b str) -> bool {
            **self == **other
        }
    }

    impl<'a> PartialEq<str> for Cow<'a, str> {
        fn eq(&self, other: &str) -> bool {
            **self == *other
        }
    }

    impl<'a> PartialEq<String> for Cow<'a, str> {
        fn eq(&self, other: &String) -> bool {
            **self == **other
        }
    }

    impl<'a, B: ?Sized + ToOwned> PartialOrd for Cow<'a, B> {
        fn partial_cmp(&self, other: &Self) -> Option<crate::cmp::Ordering> {
            (**self).partial_cmp(&**other)
        }
    }

    impl<'a, B: ?Sized + ToOwned> crate::hash::Hash for Cow<'a, B> {
        fn hash<H: crate::hash::Hasher>(&self, state: &mut H) {
            (**self).hash(state)
        }
    }

    impl<'a> From<&'a str> for Cow<'a, str> {
        fn from(s: &'a str) -> Cow<'a, str> {
            Cow::Borrowed(s)
        }
    }

    impl<'a> From<String> for Cow<'a, str> {
        fn from(s: String) -> Cow<'a, str> {
            Cow::Owned(s)
        }
    }

    impl<'a, T: Clone> From<&'a [T]> for Cow<'a, [T]> {
        fn from(s: &'a [T]) -> Cow<'a, [T]> {
            Cow::Borrowed(s)
        }
    }

    impl<'a, T: Clone> From<crate::vec::Vec<T>> for Cow<'a, [T]> {
        fn from(v: crate::vec::Vec<T>) -> Cow<'a, [T]> {
            Cow::Owned(v)
        }
    }
}

pub mod iter {
    pub trait Iterator {
        type Item;
        fn next(&mut self) -> Option<Self::Item>;
    }
    pub trait IntoIterator {
        type Item;
        type IntoIter;
        fn into_iter(self) -> Self::IntoIter;
    }
    pub trait DoubleEndedIterator: Iterator {
        fn next_back(&mut self) -> Option<Self::Item>;
    }
    pub trait ExactSizeIterator: Iterator {
        fn len(&self) -> usize {
            self.size_hint().0
        }
    }
    pub trait FusedIterator: Iterator {}
    pub trait FromIterator<A> {
        fn from_iter<T>(iter: T) -> Self;
    }
    pub trait Extend<A> {
        fn extend<T>(&mut self, iter: T);
    }
    pub trait Sum<A = Self> {
        fn sum<I>(iter: I) -> Self;
    }
    pub trait Product<A = Self> {
        fn product<I>(iter: I) -> Self;
    }
    // A type to name (`Peekable<Chars<'a>>`); peekable() returns a native.
    pub struct Peekable<I> {
        iter: I,
    }
    // `iter::from_fn(f)` in native builds (the interpreter's from_fn is
    // native): an Iterator calling f for each item.
    pub struct FromFn<F> {
        f: F,
    }
    impl<T, F: FnMut() -> Option<T>> Iterator for FromFn<F> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            (self.f)()
        }
    }
    // `iter::repeat_with(f)` in native builds: f called for each item, forever.
    pub struct RepeatWith<F> {
        f: F,
    }
    impl<T, F: FnMut() -> T> Iterator for RepeatWith<F> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            Some((self.f)())
        }
    }
    // `a.chain(&mut it)` in native builds, where `it` is a std iterator in a
    // place: pulls from `it` lazily, so the items not taken stay in it
    // (itertools TupleWindows). MIR materializes other chains.
    pub struct ChainByRef<A, B> {
        a: A,
        b: B,
    }
    impl<A: Iterator, B: Iterator<Item = A::Item>> Iterator for ChainByRef<A, B> {
        type Item = A::Item;
        fn next(&mut self) -> Option<A::Item> {
            match self.a.next() {
                Some(x) => Some(x),
                None => self.b.next(),
            }
        }
    }
}

pub mod str {
    pub trait FromStr {
        type Err;
        fn from_str(s: &str) -> Result<Self, Self::Err>;
    }
}

pub mod string {
    pub trait ToString {
        fn to_string(&self) -> String;
    }
}

pub mod hash {
    pub trait Hash {
        fn hash<H: Hasher>(&self, state: &mut H);
    }
    pub trait Hasher {
        fn finish(&self) -> u64;
        fn write(&mut self, bytes: &[u8]);
        fn write_u8(&mut self, i: u8) { self.write(&[i]) }
        fn write_u16(&mut self, i: u16) { self.write(&i.to_ne_bytes()) }
        fn write_u32(&mut self, i: u32) { self.write(&i.to_ne_bytes()) }
        fn write_u64(&mut self, i: u64) { self.write(&i.to_ne_bytes()) }
        fn write_u128(&mut self, i: u128) { self.write(&i.to_ne_bytes()) }
        fn write_usize(&mut self, i: usize) { self.write(&i.to_ne_bytes()) }
        fn write_i8(&mut self, i: i8) { self.write_u8(i as u8) }
        fn write_i16(&mut self, i: i16) { self.write_u16(i as u16) }
        fn write_i32(&mut self, i: i32) { self.write_u32(i as u32) }
        fn write_i64(&mut self, i: i64) { self.write_u64(i as u64) }
        fn write_i128(&mut self, i: i128) { self.write_u128(i as u128) }
        fn write_isize(&mut self, i: isize) { self.write_usize(i as usize) }
        fn write_length_prefix(&mut self, len: usize) { self.write_usize(len) }
        fn write_str(&mut self, s: &str) { self.write(s.as_bytes()); self.write_u8(0xff) }
    }
    pub trait BuildHasher {
        type Hasher: Hasher;
        fn build_hasher(&self) -> Self::Hasher;
        fn hash_one<T: Hash>(&self, x: T) -> u64
        where
            Self: Sized,
        {
            let mut hasher = self.build_hasher();
            x.hash(&mut hasher);
            hasher.finish()
        }
    }
}

pub mod error {
    use crate::fmt::{Debug, Display};

    pub trait Error: Debug + Display {
        fn source(&self) -> Option<&dyn Error> {
            None
        }
        fn description(&self) -> &str {
            "description() is deprecated; use Display"
        }
        fn cause(&self) -> Option<&dyn Error> {
            self.source()
        }
    }
}

pub mod backtrace {
    use crate::fmt;

    #[derive(Debug, Clone, Copy, PartialEq, Eq)]
    #[non_exhaustive]
    pub enum BacktraceStatus {
        Unsupported,
        Disabled,
        Captured,
    }

    // Frames are never captured: with RUST_LIB_BACKTRACE / RUST_BACKTRACE
    // enabled, a capture reports Unsupported rather than invented frames.
    pub struct Backtrace {
        status: BacktraceStatus,
    }

    pub struct BacktraceFrame {}

    impl Backtrace {
        pub fn capture() -> Backtrace {
            let on = |k: &str| match crate::env::var(k) {
                Ok(v) => Some(v != "0"),
                Err(_) => None,
            };
            let enabled = match on("RUST_LIB_BACKTRACE") {
                Some(b) => b,
                None => on("RUST_BACKTRACE").unwrap_or(false),
            };
            Backtrace { status: if enabled { BacktraceStatus::Unsupported } else { BacktraceStatus::Disabled } }
        }
        pub fn force_capture() -> Backtrace {
            Backtrace { status: BacktraceStatus::Unsupported }
        }
        pub const fn disabled() -> Backtrace {
            Backtrace { status: BacktraceStatus::Disabled }
        }
        pub fn status(&self) -> BacktraceStatus {
            self.status
        }
        pub fn frames(&self) -> &[BacktraceFrame] {
            &[]
        }
    }

    impl fmt::Display for Backtrace {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            match self.status {
                BacktraceStatus::Disabled => f.write_str("disabled backtrace"),
                _ => f.write_str("unsupported backtrace"),
            }
        }
    }

    impl fmt::Debug for Backtrace {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            match self.status {
                BacktraceStatus::Disabled => f.write_str("<disabled>"),
                _ => f.write_str("<unsupported>"),
            }
        }
    }
}

pub mod ascii {
    /// The escape of one byte, as `core::ascii::escape_default` yields it:
    /// `\t` `\r` `\n` `\'` `\"` `\\`, printable ASCII as itself, else `\xNN`.
    #[derive(Clone)]
    pub struct EscapeDefault {
        data: [u8; 4],
        pos: usize,
        len: usize,
    }

    pub fn escape_default(c: u8) -> EscapeDefault {
        const HEX: &[u8; 16] = b"0123456789abcdef";
        let (data, len) = match c {
            b'\t' => ([b'\\', b't', 0, 0], 2),
            b'\r' => ([b'\\', b'r', 0, 0], 2),
            b'\n' => ([b'\\', b'n', 0, 0], 2),
            b'\\' => ([b'\\', b'\\', 0, 0], 2),
            b'\'' => ([b'\\', b'\'', 0, 0], 2),
            b'"' => ([b'\\', b'"', 0, 0], 2),
            0x20..=0x7e => ([c, 0, 0, 0], 1),
            _ => ([b'\\', b'x', HEX[(c >> 4) as usize], HEX[(c & 0xf) as usize]], 4),
        };
        EscapeDefault { data, pos: 0, len }
    }

    impl Iterator for EscapeDefault {
        type Item = u8;
        fn next(&mut self) -> Option<u8> {
            if self.pos < self.len {
                let b = self.data[self.pos];
                self.pos += 1;
                Some(b)
            } else {
                None
            }
        }
        fn size_hint(&self) -> (usize, Option<usize>) {
            let n = self.len - self.pos;
            (n, Some(n))
        }
    }

    impl DoubleEndedIterator for EscapeDefault {
        fn next_back(&mut self) -> Option<u8> {
            if self.pos < self.len {
                self.len -= 1;
                Some(self.data[self.len])
            } else {
                None
            }
        }
    }

    impl ExactSizeIterator for EscapeDefault {}

    impl crate::fmt::Display for EscapeDefault {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            for i in self.pos..self.len {
                f.write_char(self.data[i] as char)?;
            }
            Ok(())
        }
    }

    impl crate::fmt::Debug for EscapeDefault {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.write_str("EscapeDefault { .. }")
        }
    }
}

pub mod mem {}
pub mod ptr {}
pub mod arch {
    // __gorust_cpuid / __gorust_xgetbv are natives (CPUID / XGETBV).
    pub mod x86_64 {
        #[derive(Clone, Copy, Debug, PartialEq, Eq, Hash)]
        pub struct CpuidResult {
            pub eax: u32,
            pub ebx: u32,
            pub ecx: u32,
            pub edx: u32,
        }
        pub const _XCR_XFEATURE_ENABLED_MASK: u32 = 0;
        pub unsafe fn __cpuid(leaf: u32) -> CpuidResult {
            __cpuid_count(leaf, 0)
        }
        pub unsafe fn __cpuid_count(leaf: u32, sub_leaf: u32) -> CpuidResult {
            let r: (u32, u32, u32, u32) = crate::arch::__gorust_cpuid(leaf, sub_leaf);
            CpuidResult { eax: r.0, ebx: r.1, ecx: r.2, edx: r.3 }
        }
        pub unsafe fn _xgetbv(xcr: u32) -> u64 {
            crate::arch::__gorust_xgetbv(xcr)
        }

        // SSE2/SSSE3/SSE4.1/SHA/AVX2 intrinsics (the ones the sha1/sha2
        // crates use), as portable Rust on 32-bit lanes: lane 0 holds bits
        // 31:0. Immediates rustc takes as const generics are plain args.
        #[derive(Clone, Copy, Debug)]
        pub struct __m128i([u32; 4]);
        #[derive(Clone, Copy, Debug)]
        pub struct __m256i([u32; 8]);

        fn m_bytes(a: __m128i) -> [u8; 16] {
            let mut b = [0u8; 16];
            for i in 0..4 {
                let l = a.0[i].to_le_bytes();
                for j in 0..4 {
                    b[i * 4 + j] = l[j];
                }
            }
            b
        }
        fn m_from_bytes(b: [u8; 16]) -> __m128i {
            let mut l = [0u32; 4];
            for i in 0..4 {
                l[i] = u32::from_le_bytes([b[i * 4], b[i * 4 + 1], b[i * 4 + 2], b[i * 4 + 3]]);
            }
            __m128i(l)
        }
        fn m_q(a: __m128i) -> [u64; 2] {
            [(a.0[0] as u64) | ((a.0[1] as u64) << 32), (a.0[2] as u64) | ((a.0[3] as u64) << 32)]
        }
        fn m_from_q(q: [u64; 2]) -> __m128i {
            __m128i([q[0] as u32, (q[0] >> 32) as u32, q[1] as u32, (q[1] >> 32) as u32])
        }
        fn m256_lo(a: __m256i) -> __m128i {
            __m128i([a.0[0], a.0[1], a.0[2], a.0[3]])
        }
        fn m256_hi(a: __m256i) -> __m128i {
            __m128i([a.0[4], a.0[5], a.0[6], a.0[7]])
        }
        fn m256_of(lo: __m128i, hi: __m128i) -> __m256i {
            __m256i([lo.0[0], lo.0[1], lo.0[2], lo.0[3], hi.0[0], hi.0[1], hi.0[2], hi.0[3]])
        }

        pub unsafe fn _mm_setzero_si128() -> __m128i {
            __m128i([0; 4])
        }
        pub unsafe fn _mm_set_epi32(e3: i32, e2: i32, e1: i32, e0: i32) -> __m128i {
            __m128i([e0 as u32, e1 as u32, e2 as u32, e3 as u32])
        }
        pub unsafe fn _mm_setr_epi32(e0: i32, e1: i32, e2: i32, e3: i32) -> __m128i {
            __m128i([e0 as u32, e1 as u32, e2 as u32, e3 as u32])
        }
        pub unsafe fn _mm_set_epi64x(e1: i64, e0: i64) -> __m128i {
            m_from_q([e0 as u64, e1 as u64])
        }
        pub unsafe fn _mm_loadu_si128(mem_addr: *const __m128i) -> __m128i {
            let p = mem_addr as *const u8;
            let mut b = [0u8; 16];
            for i in 0..16 {
                b[i] = *p.add(i);
            }
            m_from_bytes(b)
        }
        pub unsafe fn _mm_storeu_si128(mem_addr: *mut __m128i, a: __m128i) {
            let p = mem_addr as *mut u8;
            let b = m_bytes(a);
            for i in 0..16 {
                *p.add(i) = b[i];
            }
        }
        pub unsafe fn _mm_add_epi32(a: __m128i, b: __m128i) -> __m128i {
            let mut r = [0u32; 4];
            for i in 0..4 {
                r[i] = a.0[i].wrapping_add(b.0[i]);
            }
            __m128i(r)
        }
        pub unsafe fn _mm_add_epi64(a: __m128i, b: __m128i) -> __m128i {
            let (x, y) = (m_q(a), m_q(b));
            m_from_q([x[0].wrapping_add(y[0]), x[1].wrapping_add(y[1])])
        }
        pub unsafe fn _mm_xor_si128(a: __m128i, b: __m128i) -> __m128i {
            __m128i([a.0[0] ^ b.0[0], a.0[1] ^ b.0[1], a.0[2] ^ b.0[2], a.0[3] ^ b.0[3]])
        }
        pub unsafe fn _mm_shuffle_epi8(a: __m128i, b: __m128i) -> __m128i {
            let (x, m) = (m_bytes(a), m_bytes(b));
            let mut r = [0u8; 16];
            for i in 0..16 {
                r[i] = if m[i] & 0x80 != 0 { 0 } else { x[(m[i] & 15) as usize] };
            }
            m_from_bytes(r)
        }
        pub unsafe fn _mm_shuffle_epi32(a: __m128i, imm8: i32) -> __m128i {
            let mut r = [0u32; 4];
            for i in 0..4 {
                r[i] = a.0[((imm8 >> (2 * i)) & 3) as usize];
            }
            __m128i(r)
        }
        pub unsafe fn _mm_extract_epi32(a: __m128i, imm8: i32) -> i32 {
            a.0[(imm8 & 3) as usize] as i32
        }
        pub unsafe fn _mm_alignr_epi8(a: __m128i, b: __m128i, imm8: i32) -> __m128i {
            let (hi, lo) = (m_bytes(a), m_bytes(b));
            let n = (imm8 & 0xff) as usize;
            let mut r = [0u8; 16];
            for i in 0..16 {
                let k = i + n;
                r[i] = if k < 16 { lo[k] } else if k < 32 { hi[k - 16] } else { 0 };
            }
            m_from_bytes(r)
        }
        pub unsafe fn _mm_blend_epi16(a: __m128i, b: __m128i, imm8: i32) -> __m128i {
            let (x, y) = (m_bytes(a), m_bytes(b));
            let mut r = [0u8; 16];
            for i in 0..8 {
                let src = if imm8 & (1 << i) != 0 { &y } else { &x };
                r[2 * i] = src[2 * i];
                r[2 * i + 1] = src[2 * i + 1];
            }
            m_from_bytes(r)
        }
        pub unsafe fn _mm_srli_epi64(a: __m128i, imm8: i32) -> __m128i {
            let q = m_q(a);
            let n = imm8 as u32;
            if n > 63 {
                return __m128i([0; 4]);
            }
            m_from_q([q[0] >> n, q[1] >> n])
        }
        pub unsafe fn _mm_slli_epi64(a: __m128i, imm8: i32) -> __m128i {
            let q = m_q(a);
            let n = imm8 as u32;
            if n > 63 {
                return __m128i([0; 4]);
            }
            m_from_q([q[0] << n, q[1] << n])
        }

        fn sha1_f(func: i32, b: u32, c: u32, d: u32) -> (u32, u32) {
            match func & 3 {
                0 => ((b & c) ^ (!b & d), 0x5A82_7999),
                1 => (b ^ c ^ d, 0x6ED9_EBA1),
                2 => ((b & c) ^ (b & d) ^ (c & d), 0x8F1B_BCDC),
                _ => (b ^ c ^ d, 0xCA62_C1D6),
            }
        }
        pub unsafe fn _mm_sha1rnds4_epu32(a: __m128i, b: __m128i, func: i32) -> __m128i {
            let (mut aa, mut bb, mut cc, mut dd) = (a.0[3], a.0[2], a.0[1], a.0[0]);
            let mut ee = 0u32;
            let w = [b.0[3], b.0[2], b.0[1], b.0[0]];
            for i in 0..4 {
                let (f, k) = sha1_f(func, bb, cc, dd);
                let na = f.wrapping_add(aa.rotate_left(5)).wrapping_add(w[i]).wrapping_add(ee).wrapping_add(k);
                ee = dd;
                dd = cc;
                cc = bb.rotate_left(30);
                bb = aa;
                aa = na;
            }
            __m128i([dd, cc, bb, aa])
        }
        pub unsafe fn _mm_sha1nexte_epu32(a: __m128i, b: __m128i) -> __m128i {
            __m128i([b.0[0], b.0[1], b.0[2], b.0[3].wrapping_add(a.0[3].rotate_left(30))])
        }
        pub unsafe fn _mm_sha1msg1_epu32(a: __m128i, b: __m128i) -> __m128i {
            let (w0, w1, w2, w3, w4, w5) = (a.0[3], a.0[2], a.0[1], a.0[0], b.0[3], b.0[2]);
            __m128i([w5 ^ w3, w4 ^ w2, w3 ^ w1, w2 ^ w0])
        }
        pub unsafe fn _mm_sha1msg2_epu32(a: __m128i, b: __m128i) -> __m128i {
            let (w13, w14, w15) = (b.0[2], b.0[1], b.0[0]);
            let w16 = (a.0[3] ^ w13).rotate_left(1);
            let w17 = (a.0[2] ^ w14).rotate_left(1);
            let w18 = (a.0[1] ^ w15).rotate_left(1);
            let w19 = (a.0[0] ^ w16).rotate_left(1);
            __m128i([w19, w18, w17, w16])
        }
        pub unsafe fn _mm_sha256rnds2_epu32(a: __m128i, b: __m128i, k: __m128i) -> __m128i {
            let (mut sa, mut sb, mut sc, mut sd) = (b.0[3], b.0[2], a.0[3], a.0[2]);
            let (mut se, mut sf, mut sg, mut sh) = (b.0[1], b.0[0], a.0[1], a.0[0]);
            let wk = [k.0[0], k.0[1]];
            for i in 0..2 {
                let ch = (se & sf) ^ (!se & sg);
                let maj = (sa & sb) ^ (sa & sc) ^ (sb & sc);
                let s1 = se.rotate_right(6) ^ se.rotate_right(11) ^ se.rotate_right(25);
                let s0 = sa.rotate_right(2) ^ sa.rotate_right(13) ^ sa.rotate_right(22);
                let t = ch.wrapping_add(s1).wrapping_add(wk[i]).wrapping_add(sh);
                let na = t.wrapping_add(maj).wrapping_add(s0);
                let ne = t.wrapping_add(sd);
                sh = sg;
                sg = sf;
                sf = se;
                se = ne;
                sd = sc;
                sc = sb;
                sb = sa;
                sa = na;
            }
            __m128i([sf, se, sb, sa])
        }
        pub unsafe fn _mm_sha256msg1_epu32(a: __m128i, b: __m128i) -> __m128i {
            let s0 = |x: u32| x.rotate_right(7) ^ x.rotate_right(18) ^ (x >> 3);
            let (w0, w1, w2, w3, w4) = (a.0[0], a.0[1], a.0[2], a.0[3], b.0[0]);
            __m128i([
                w0.wrapping_add(s0(w1)),
                w1.wrapping_add(s0(w2)),
                w2.wrapping_add(s0(w3)),
                w3.wrapping_add(s0(w4)),
            ])
        }
        pub unsafe fn _mm_sha256msg2_epu32(a: __m128i, b: __m128i) -> __m128i {
            let s1 = |x: u32| x.rotate_right(17) ^ x.rotate_right(19) ^ (x >> 10);
            let (w14, w15) = (b.0[2], b.0[3]);
            let w16 = a.0[0].wrapping_add(s1(w14));
            let w17 = a.0[1].wrapping_add(s1(w15));
            let w18 = a.0[2].wrapping_add(s1(w16));
            let w19 = a.0[3].wrapping_add(s1(w17));
            __m128i([w16, w17, w18, w19])
        }

        pub unsafe fn _mm256_setzero_si256() -> __m256i {
            __m256i([0; 8])
        }
        pub unsafe fn _mm256_set_epi64x(e3: i64, e2: i64, e1: i64, e0: i64) -> __m256i {
            m256_of(m_from_q([e0 as u64, e1 as u64]), m_from_q([e2 as u64, e3 as u64]))
        }
        pub unsafe fn _mm256_set_m128i(hi: __m128i, lo: __m128i) -> __m256i {
            m256_of(lo, hi)
        }
        pub unsafe fn _mm256_insertf128_si256(a: __m256i, b: __m128i, imm8: i32) -> __m256i {
            if imm8 & 1 == 0 { m256_of(b, m256_hi(a)) } else { m256_of(m256_lo(a), b) }
        }
        pub unsafe fn _mm256_extracti128_si256(a: __m256i, imm8: i32) -> __m128i {
            if imm8 & 1 == 0 { m256_lo(a) } else { m256_hi(a) }
        }
        pub unsafe fn _mm256_add_epi64(a: __m256i, b: __m256i) -> __m256i {
            m256_of(_mm_add_epi64(m256_lo(a), m256_lo(b)), _mm_add_epi64(m256_hi(a), m256_hi(b)))
        }
        pub unsafe fn _mm256_xor_si256(a: __m256i, b: __m256i) -> __m256i {
            m256_of(_mm_xor_si128(m256_lo(a), m256_lo(b)), _mm_xor_si128(m256_hi(a), m256_hi(b)))
        }
        pub unsafe fn _mm256_shuffle_epi8(a: __m256i, b: __m256i) -> __m256i {
            m256_of(_mm_shuffle_epi8(m256_lo(a), m256_lo(b)), _mm_shuffle_epi8(m256_hi(a), m256_hi(b)))
        }
        pub unsafe fn _mm256_alignr_epi8(a: __m256i, b: __m256i, imm8: i32) -> __m256i {
            m256_of(_mm_alignr_epi8(m256_lo(a), m256_lo(b), imm8), _mm_alignr_epi8(m256_hi(a), m256_hi(b), imm8))
        }
        pub unsafe fn _mm256_srli_epi64(a: __m256i, imm8: i32) -> __m256i {
            m256_of(_mm_srli_epi64(m256_lo(a), imm8), _mm_srli_epi64(m256_hi(a), imm8))
        }
        pub unsafe fn _mm256_slli_epi64(a: __m256i, imm8: i32) -> __m256i {
            m256_of(_mm_slli_epi64(m256_lo(a), imm8), _mm_slli_epi64(m256_hi(a), imm8))
        }
    }
    // is_x86_feature_detected!: CPUID bits, with AVX / AVX-512 also
    // requiring the OS to save their registers (XCR0), as std does.
    pub fn __gorust_x86_feature(name: &str) -> bool {
        let r = unsafe { x86_64::__cpuid(0) };
        let max = r.eax;
        let l1 = unsafe { x86_64::__cpuid(1) };
        let l7 = if max >= 7 { unsafe { x86_64::__cpuid_count(7, 0) } } else { x86_64::CpuidResult { eax: 0, ebx: 0, ecx: 0, edx: 0 } };
        let ext = unsafe { x86_64::__cpuid(0x8000_0000) }.eax;
        let e1 = if ext >= 0x8000_0001 { unsafe { x86_64::__cpuid(0x8000_0001) } } else { x86_64::CpuidResult { eax: 0, ebx: 0, ecx: 0, edx: 0 } };
        let osxsave = l1.ecx & (1 << 27) != 0;
        let xcr0 = if osxsave { unsafe { x86_64::_xgetbv(0) } } else { 0 };
        let avx_os = xcr0 & 0b110 == 0b110;
        let avx512_os = avx_os && xcr0 & 0b1110_0000 == 0b1110_0000;
        let bit = |v: u32, b: u32| v & (1 << b) != 0;
        match name {
            "fxsr" => bit(l1.edx, 24),
            "sse" => bit(l1.edx, 25),
            "sse2" => bit(l1.edx, 26),
            "sse3" => bit(l1.ecx, 0),
            "pclmulqdq" => bit(l1.ecx, 1),
            "ssse3" => bit(l1.ecx, 9),
            "fma" => bit(l1.ecx, 12) && avx_os,
            "cmpxchg16b" => bit(l1.ecx, 13),
            "sse4.1" => bit(l1.ecx, 19),
            "sse4.2" => bit(l1.ecx, 20),
            "movbe" => bit(l1.ecx, 22),
            "popcnt" => bit(l1.ecx, 23),
            "aes" => bit(l1.ecx, 25),
            "xsave" => bit(l1.ecx, 26),
            "avx" => bit(l1.ecx, 28) && avx_os,
            "f16c" => bit(l1.ecx, 29) && avx_os,
            "rdrand" => bit(l1.ecx, 30),
            "bmi1" => bit(l7.ebx, 3),
            "avx2" => bit(l7.ebx, 5) && avx_os,
            "bmi2" => bit(l7.ebx, 8),
            "avx512f" => bit(l7.ebx, 16) && avx512_os,
            "avx512dq" => bit(l7.ebx, 17) && avx512_os,
            "rdseed" => bit(l7.ebx, 18),
            "adx" => bit(l7.ebx, 19),
            "avx512cd" => bit(l7.ebx, 28) && avx512_os,
            "sha" => bit(l7.ebx, 29),
            "avx512bw" => bit(l7.ebx, 30) && avx512_os,
            "avx512vl" => bit(l7.ebx, 31) && avx512_os,
            "lzcnt" => bit(e1.ecx, 5),
            "sse4a" => bit(e1.ecx, 6),
            "tbm" => bit(e1.ecx, 21),
            _ => false,
        }
    }
    pub mod x86 {
        pub use super::x86_64::*;
    }
}
pub mod process {
    pub trait Termination {}

    // std::process over a few leaf natives (`__gr_proc_*`: the interpreter's
    // Go natives; natively the `__gorust_io::proc_*` shims): spawn with
    // piped / inherited / null stdio, wait, kill, and fd reads and writes.
    // Unix semantics: an ExitStatus is the raw wait status.

    const INHERIT: i32 = 0;
    const PIPED: i32 = 1;
    const NULL: i32 = 2;
    const UNSET: i32 = -1;

    pub struct Stdio(i32);

    impl Stdio {
        pub fn piped() -> Stdio {
            Stdio(PIPED)
        }
        pub fn inherit() -> Stdio {
            Stdio(INHERIT)
        }
        pub fn null() -> Stdio {
            Stdio(NULL)
        }
    }

    impl crate::fmt::Debug for Stdio {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("Stdio").finish_non_exhaustive()
        }
    }

    pub struct Command {
        program: String,
        args: Vec<String>,
        envs: Vec<(String, Option<String>)>,
        clear: bool,
        cwd: Option<String>,
        stdio: [i32; 3],
    }

    fn os_string<S: AsRef<crate::ffi::OsStr>>(s: S) -> String {
        s.as_ref().to_string_lossy().into_owned()
    }

    impl Command {
        pub fn new<S: AsRef<crate::ffi::OsStr>>(program: S) -> Command {
            Command { program: os_string(program), args: Vec::new(), envs: Vec::new(), clear: false, cwd: None, stdio: [UNSET, UNSET, UNSET] }
        }
        pub fn arg<S: AsRef<crate::ffi::OsStr>>(&mut self, arg: S) -> &mut Command {
            self.args.push(os_string(arg));
            self
        }
        pub fn args<I: IntoIterator<Item = S>, S: AsRef<crate::ffi::OsStr>>(&mut self, args: I) -> &mut Command {
            for a in args {
                self.args.push(os_string(a));
            }
            self
        }
        pub fn env<K: AsRef<crate::ffi::OsStr>, V: AsRef<crate::ffi::OsStr>>(&mut self, key: K, val: V) -> &mut Command {
            self.set_env(os_string(key), Some(os_string(val)));
            self
        }
        pub fn envs<I: IntoIterator<Item = (K, V)>, K: AsRef<crate::ffi::OsStr>, V: AsRef<crate::ffi::OsStr>>(&mut self, vars: I) -> &mut Command {
            for (k, v) in vars {
                self.set_env(os_string(k), Some(os_string(v)));
            }
            self
        }
        pub fn env_remove<K: AsRef<crate::ffi::OsStr>>(&mut self, key: K) -> &mut Command {
            self.set_env(os_string(key), None);
            self
        }
        pub fn env_clear(&mut self) -> &mut Command {
            self.clear = true;
            self.envs.clear();
            self
        }
        fn set_env(&mut self, key: String, val: Option<String>) {
            self.envs.retain(|(k, _)| *k != key);
            self.envs.push((key, val));
        }
        pub fn current_dir<P: AsRef<crate::path::Path>>(&mut self, dir: P) -> &mut Command {
            self.cwd = Some(dir.as_ref().to_string_lossy().into_owned());
            self
        }
        pub fn stdin<T: Into<Stdio>>(&mut self, cfg: T) -> &mut Command {
            self.stdio[0] = cfg.into().0;
            self
        }
        pub fn stdout<T: Into<Stdio>>(&mut self, cfg: T) -> &mut Command {
            self.stdio[1] = cfg.into().0;
            self
        }
        pub fn stderr<T: Into<Stdio>>(&mut self, cfg: T) -> &mut Command {
            self.stdio[2] = cfg.into().0;
            self
        }
        pub fn get_program(&self) -> &crate::ffi::OsStr {
            crate::ffi::OsStr::new(&self.program)
        }
        pub fn get_args(&self) -> crate::vec::IntoIter<&crate::ffi::OsStr> {
            let v: Vec<&crate::ffi::OsStr> = self.args.iter().map(|a| crate::ffi::OsStr::new(a)).collect();
            v.into_iter()
        }
        pub fn get_current_dir(&self) -> Option<&crate::path::Path> {
            self.cwd.as_ref().map(|d| crate::path::Path::new(d))
        }
        fn spawn_with(&mut self, defaults: [i32; 3]) -> crate::io::Result<Child> {
            let mut argv = self.program.clone();
            for a in &self.args {
                argv.push('\0');
                argv.push_str(a);
            }
            let mut env: Vec<(String, String)> = if self.clear { Vec::new() } else { crate::env::vars().collect() };
            for (k, v) in &self.envs {
                env.retain(|(ek, _)| ek != k);
                if let Some(v) = v {
                    env.push((k.clone(), v.clone()));
                }
            }
            let mut envp = String::new();
            for (k, v) in &env {
                envp.push_str(k);
                envp.push('=');
                envp.push_str(v);
                envp.push('\0');
            }
            let mut modes = defaults;
            for i in 0..3 {
                if self.stdio[i] != UNSET {
                    modes[i] = self.stdio[i];
                }
            }
            let cwd = match &self.cwd {
                Some(d) => d.clone(),
                None => String::new(),
            };
            let (pid, i, o, e) = crate::process::__gr_proc_spawn(&argv, &envp, &cwd, modes[0], modes[1], modes[2])?;
            Ok(Child {
                pid,
                status: None,
                stdin: if i >= 0 { Some(ChildStdin { fd: i }) } else { None },
                stdout: if o >= 0 { Some(ChildStdout { fd: o }) } else { None },
                stderr: if e >= 0 { Some(ChildStderr { fd: e }) } else { None },
            })
        }
        pub fn spawn(&mut self) -> crate::io::Result<Child> {
            self.spawn_with([INHERIT, INHERIT, INHERIT])
        }
        pub fn output(&mut self) -> crate::io::Result<Output> {
            self.spawn_with([NULL, PIPED, PIPED])?.wait_with_output()
        }
        pub fn status(&mut self) -> crate::io::Result<ExitStatus> {
            self.spawn_with([INHERIT, INHERIT, INHERIT])?.wait()
        }
    }

    // std's unix Debug: `cd "dir" && env -i K="v" "prog" "arg"`.
    impl crate::fmt::Debug for Command {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            if let Some(d) = &self.cwd {
                write!(f, "cd {:?} && ", d)?;
            }
            if self.clear {
                f.write_str("env -i ")?;
            } else {
                let mut removed = false;
                for (k, v) in &self.envs {
                    if v.is_none() {
                        if !removed {
                            f.write_str("env ")?;
                            removed = true;
                        }
                        write!(f, "-u {} ", k)?;
                    }
                }
            }
            for (k, v) in &self.envs {
                if let Some(v) = v {
                    write!(f, "{}={:?} ", k, v)?;
                }
            }
            write!(f, "{:?}", self.program)?;
            for a in &self.args {
                write!(f, " {:?}", a)?;
            }
            Ok(())
        }
    }

    pub struct Child {
        pid: i64,
        status: Option<ExitStatus>,
        pub stdin: Option<ChildStdin>,
        pub stdout: Option<ChildStdout>,
        pub stderr: Option<ChildStderr>,
    }

    impl Child {
        pub fn id(&self) -> u32 {
            self.pid as u32
        }
        pub fn wait(&mut self) -> crate::io::Result<ExitStatus> {
            drop(self.stdin.take());
            if let Some(s) = self.status {
                return Ok(s);
            }
            let raw = crate::process::__gr_proc_wait(self.pid, true)?;
            let s = ExitStatus(raw as i32);
            self.status = Some(s);
            Ok(s)
        }
        pub fn try_wait(&mut self) -> crate::io::Result<Option<ExitStatus>> {
            if let Some(s) = self.status {
                return Ok(Some(s));
            }
            let raw = crate::process::__gr_proc_wait(self.pid, false)?;
            if raw < 0 {
                return Ok(None);
            }
            let s = ExitStatus(raw as i32);
            self.status = Some(s);
            Ok(Some(s))
        }
        pub fn kill(&mut self) -> crate::io::Result<()> {
            if self.status.is_some() {
                return Ok(());
            }
            crate::process::__gr_proc_kill(self.pid)
        }
        pub fn wait_with_output(mut self) -> crate::io::Result<Output> {
            drop(self.stdin.take());
            let o = match self.stdout.take() {
                Some(s) => s.into_fd(),
                None => -1,
            };
            let e = match self.stderr.take() {
                Some(s) => s.into_fd(),
                None => -1,
            };
            let (stdout, stderr) = crate::process::__gr_proc_read2(o, e)?;
            let status = self.wait()?;
            Ok(Output { status, stdout, stderr })
        }
    }

    impl crate::fmt::Debug for Child {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("Child")
                .field("stdin", &self.stdin)
                .field("stdout", &self.stdout)
                .field("stderr", &self.stderr)
                .finish_non_exhaustive()
        }
    }

    pub struct ChildStdin {
        fd: i64,
    }

    impl ChildStdin {
        pub fn write(&mut self, buf: &[u8]) -> crate::io::Result<usize> {
            crate::process::__gr_proc_write(self.fd, buf)
        }
        pub fn write_all(&mut self, mut buf: &[u8]) -> crate::io::Result<()> {
            while !buf.is_empty() {
                let n = self.write(buf)?;
                if n == 0 {
                    return Err(crate::io::Error::new(crate::io::ErrorKind::WriteZero, "failed to write whole buffer"));
                }
                buf = &buf[n..];
            }
            Ok(())
        }
        pub fn flush(&mut self) -> crate::io::Result<()> {
            Ok(())
        }
    }

    impl crate::io::Write for ChildStdin {}

    impl Drop for ChildStdin {
        fn drop(&mut self) {
            crate::process::__gr_proc_close(self.fd);
        }
    }

    impl crate::fmt::Debug for ChildStdin {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("ChildStdin").finish_non_exhaustive()
        }
    }

    pub struct ChildStdout {
        fd: i64,
    }

    pub struct ChildStderr {
        fd: i64,
    }

    impl ChildStdout {
        fn into_fd(self) -> i64 {
            let fd = self.fd;
            crate::mem::forget(self);
            fd
        }
        pub fn read(&mut self, buf: &mut [u8]) -> crate::io::Result<usize> {
            crate::process::__gr_proc_read(self.fd, buf)
        }
        pub fn read_to_end(&mut self, out: &mut Vec<u8>) -> crate::io::Result<usize> {
            let mut buf = [0u8; 4096];
            let mut total = 0;
            loop {
                let n = self.read(&mut buf)?;
                if n == 0 {
                    return Ok(total);
                }
                out.extend_from_slice(&buf[..n]);
                total += n;
            }
        }
        pub fn read_to_string(&mut self, out: &mut String) -> crate::io::Result<usize> {
            let mut v = Vec::new();
            let n = self.read_to_end(&mut v)?;
            match String::from_utf8(v) {
                Ok(s) => {
                    out.push_str(&s);
                    Ok(n)
                }
                Err(_) => Err(crate::io::Error::new(crate::io::ErrorKind::InvalidData, "stream did not contain valid UTF-8")),
            }
        }
    }

    impl ChildStderr {
        fn into_fd(self) -> i64 {
            let fd = self.fd;
            crate::mem::forget(self);
            fd
        }
        pub fn read(&mut self, buf: &mut [u8]) -> crate::io::Result<usize> {
            crate::process::__gr_proc_read(self.fd, buf)
        }
        pub fn read_to_end(&mut self, out: &mut Vec<u8>) -> crate::io::Result<usize> {
            let mut buf = [0u8; 4096];
            let mut total = 0;
            loop {
                let n = self.read(&mut buf)?;
                if n == 0 {
                    return Ok(total);
                }
                out.extend_from_slice(&buf[..n]);
                total += n;
            }
        }
        pub fn read_to_string(&mut self, out: &mut String) -> crate::io::Result<usize> {
            let mut v = Vec::new();
            let n = self.read_to_end(&mut v)?;
            match String::from_utf8(v) {
                Ok(s) => {
                    out.push_str(&s);
                    Ok(n)
                }
                Err(_) => Err(crate::io::Error::new(crate::io::ErrorKind::InvalidData, "stream did not contain valid UTF-8")),
            }
        }
    }

    impl crate::io::Read for ChildStdout {}
    impl crate::io::Read for ChildStderr {}

    impl Drop for ChildStdout {
        fn drop(&mut self) {
            crate::process::__gr_proc_close(self.fd);
        }
    }

    impl Drop for ChildStderr {
        fn drop(&mut self) {
            crate::process::__gr_proc_close(self.fd);
        }
    }

    impl crate::fmt::Debug for ChildStdout {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("ChildStdout").finish_non_exhaustive()
        }
    }

    impl crate::fmt::Debug for ChildStderr {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("ChildStderr").finish_non_exhaustive()
        }
    }

    #[derive(Clone, Copy, PartialEq, Eq)]
    pub struct ExitStatus(i32);

    impl ExitStatus {
        pub fn success(&self) -> bool {
            self.0 == 0
        }
        pub fn code(&self) -> Option<i32> {
            if self.0 & 0x7f == 0 {
                Some((self.0 >> 8) & 0xff)
            } else {
                None
            }
        }
        fn signal(&self) -> Option<i32> {
            let s = self.0 & 0x7f;
            if s != 0 && s != 0x7f {
                Some(s)
            } else {
                None
            }
        }
    }

    impl crate::fmt::Debug for ExitStatus {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            write!(f, "ExitStatus(unix_wait_status({}))", self.0)
        }
    }

    fn signal_name(s: i32) -> &'static str {
        match s {
            1 => " (SIGHUP)",
            2 => " (SIGINT)",
            3 => " (SIGQUIT)",
            4 => " (SIGILL)",
            5 => " (SIGTRAP)",
            6 => " (SIGABRT)",
            7 => " (SIGBUS)",
            8 => " (SIGFPE)",
            9 => " (SIGKILL)",
            10 => " (SIGUSR1)",
            11 => " (SIGSEGV)",
            12 => " (SIGUSR2)",
            13 => " (SIGPIPE)",
            14 => " (SIGALRM)",
            15 => " (SIGTERM)",
            _ => "",
        }
    }

    impl crate::fmt::Display for ExitStatus {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            if let Some(c) = self.code() {
                write!(f, "exit status: {}", c)
            } else if let Some(s) = self.signal() {
                if self.0 & 0x80 != 0 {
                    write!(f, "signal: {}{} (core dumped)", s, signal_name(s))
                } else {
                    write!(f, "signal: {}{}", s, signal_name(s))
                }
            } else {
                write!(f, "unrecognized wait status: {} {:#x}", self.0, self.0)
            }
        }
    }

    #[derive(Clone, PartialEq, Eq)]
    pub struct Output {
        pub status: ExitStatus,
        pub stdout: Vec<u8>,
        pub stderr: Vec<u8>,
    }

    impl crate::fmt::Debug for Output {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            let mut d = f.debug_struct("Output");
            d.field("status", &self.status);
            match crate::str::from_utf8(&self.stdout) {
                Ok(s) => d.field("stdout", &s),
                Err(_) => d.field("stdout", &self.stdout),
            };
            match crate::str::from_utf8(&self.stderr) {
                Ok(s) => d.field("stderr", &s),
                Err(_) => d.field("stderr", &self.stderr),
            };
            d.finish()
        }
    }
}
pub mod io {
    pub trait Read {}
    pub trait Write {}
    pub trait BufRead {}
    pub trait Seek {}
    pub trait IsTerminal {}

    #[derive(Clone, Copy, PartialEq, Eq, Debug)]
    pub enum SeekFrom {
        Start(u64),
        End(i64),
        Current(i64),
    }
    pub type Result<T, E = Error> = crate::result::Result<T, E>;

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Debug, Hash)]
    #[non_exhaustive]
    pub enum ErrorKind {
        NotFound,
        PermissionDenied,
        ConnectionRefused,
        ConnectionReset,
        HostUnreachable,
        NetworkUnreachable,
        ConnectionAborted,
        NotConnected,
        AddrInUse,
        AddrNotAvailable,
        NetworkDown,
        BrokenPipe,
        AlreadyExists,
        WouldBlock,
        NotADirectory,
        IsADirectory,
        DirectoryNotEmpty,
        ReadOnlyFilesystem,
        FilesystemLoop,
        StaleNetworkFileHandle,
        InvalidInput,
        InvalidData,
        TimedOut,
        WriteZero,
        StorageFull,
        NotSeekable,
        QuotaExceeded,
        FileTooLarge,
        ResourceBusy,
        ExecutableFileBusy,
        Deadlock,
        CrossesDevices,
        TooManyLinks,
        InvalidFilename,
        ArgumentListTooLong,
        Interrupted,
        Unsupported,
        UnexpectedEof,
        OutOfMemory,
        InProgress,
        Other,
        Uncategorized,
    }
}
// std::io::Cursor for the native backend (the interpreter has a native
// Cursor; MIR lowering maps io::Cursor onto this definition). Per-inner-type
// inherent impls stand in for Cursor's `T: AsRef<[u8]>` / Write impls, so
// the shim adds no trait impls to std's own types.
pub mod __gorust_mir {
    use crate::io::{Error, ErrorKind, SeekFrom};

    #[derive(Debug, Clone, Default, PartialEq, Eq)]
    pub struct Cursor<T> {
        inner: T,
        pos: u64,
    }

    impl<T> Cursor<T> {
        pub const fn new(inner: T) -> Cursor<T> {
            Cursor { inner, pos: 0 }
        }
        pub fn into_inner(self) -> T {
            self.inner
        }
        pub const fn get_ref(&self) -> &T {
            &self.inner
        }
        pub fn get_mut(&mut self) -> &mut T {
            &mut self.inner
        }
        pub const fn position(&self) -> u64 {
            self.pos
        }
        pub fn set_position(&mut self, pos: u64) {
            self.pos = pos;
        }
        pub fn stream_position(&mut self) -> crate::io::Result<u64> {
            Ok(self.pos)
        }
        pub fn rewind(&mut self) -> crate::io::Result<()> {
            self.pos = 0;
            Ok(())
        }
        pub fn flush(&mut self) -> crate::io::Result<()> {
            Ok(())
        }
    }

    pub struct CursorLines<T> {
        cur: Cursor<T>,
    }

    macro_rules! cursor_read_impl {
        ($([$($g:tt)*] $t:ty, $i:ident => $e:expr;)*) => { $(
            impl<$($g)*> Cursor<$t> {
                fn cursor_bytes(&self) -> &[u8] {
                    let $i = &self.inner;
                    $e
                }
                fn start(&self) -> usize {
                    let len = self.cursor_bytes().len() as u64;
                    if self.pos < len { self.pos as usize } else { len as usize }
                }
                pub fn fill_buf(&mut self) -> crate::io::Result<&[u8]> {
                    let s = self.start();
                    Ok(&self.cursor_bytes()[s..])
                }
                pub fn consume(&mut self, amt: usize) {
                    self.pos += amt as u64;
                }
                pub fn read(&mut self, buf: &mut [u8]) -> crate::io::Result<usize> {
                    let s = self.start();
                    let data = self.cursor_bytes();
                    let n = crate::cmp::min(data.len() - s, buf.len());
                    buf[..n].copy_from_slice(&data[s..s + n]);
                    self.pos += n as u64;
                    Ok(n)
                }
                pub fn read_exact(&mut self, buf: &mut [u8]) -> crate::io::Result<()> {
                    let s = self.start();
                    let data = self.cursor_bytes();
                    if data.len() - s < buf.len() {
                        self.pos = data.len() as u64;
                        return Err(Error::new(ErrorKind::UnexpectedEof, "failed to fill whole buffer"));
                    }
                    buf.copy_from_slice(&data[s..s + buf.len()]);
                    self.pos += buf.len() as u64;
                    Ok(())
                }
                pub fn read_to_end(&mut self, buf: &mut crate::vec::Vec<u8>) -> crate::io::Result<usize> {
                    let s = self.start();
                    let data = self.cursor_bytes();
                    buf.extend_from_slice(&data[s..]);
                    self.pos += (data.len() - s) as u64;
                    Ok(data.len() - s)
                }
                pub fn read_to_string(&mut self, buf: &mut crate::string::String) -> crate::io::Result<usize> {
                    let s = self.start();
                    let data = self.cursor_bytes();
                    match crate::str::from_utf8(&data[s..]) {
                        Ok(text) => {
                            buf.push_str(text);
                            self.pos += (data.len() - s) as u64;
                            Ok(data.len() - s)
                        }
                        Err(_) => Err(Error::new(ErrorKind::InvalidData, "stream did not contain valid UTF-8")),
                    }
                }
                pub fn read_until(&mut self, byte: u8, buf: &mut crate::vec::Vec<u8>) -> crate::io::Result<usize> {
                    let s = self.start();
                    let data = self.cursor_bytes();
                    let mut end = s;
                    while end < data.len() {
                        end += 1;
                        if data[end - 1] == byte {
                            break;
                        }
                    }
                    buf.extend_from_slice(&data[s..end]);
                    self.pos += (end - s) as u64;
                    Ok(end - s)
                }
                pub fn read_line(&mut self, buf: &mut crate::string::String) -> crate::io::Result<usize> {
                    let mut bytes = crate::vec::Vec::new();
                    let n = self.read_until(b'\n', &mut bytes)?;
                    match crate::string::String::from_utf8(bytes) {
                        Ok(text) => {
                            buf.push_str(&text);
                            Ok(n)
                        }
                        Err(_) => Err(Error::new(ErrorKind::InvalidData, "stream did not contain valid UTF-8")),
                    }
                }
                pub fn lines(self) -> CursorLines<$t> {
                    CursorLines { cur: self }
                }
                pub fn seek(&mut self, style: SeekFrom) -> crate::io::Result<u64> {
                    let (base, off) = match style {
                        SeekFrom::Start(n) => {
                            self.pos = n;
                            return Ok(n);
                        }
                        SeekFrom::End(n) => (self.cursor_bytes().len() as u64, n),
                        SeekFrom::Current(n) => (self.pos, n),
                    };
                    let target = if off >= 0 { base.checked_add(off as u64) } else { base.checked_sub(0u64.wrapping_sub(off as u64)) };
                    match target {
                        Some(n) => {
                            self.pos = n;
                            Ok(n)
                        }
                        None => Err(Error::new(ErrorKind::InvalidInput, "invalid seek to a negative or overflowing position")),
                    }
                }
            }

            impl<$($g)*> Iterator for CursorLines<$t> {
                type Item = crate::result::Result<crate::string::String, Error>;
                fn next(&mut self) -> Option<crate::result::Result<crate::string::String, Error>> {
                    let mut line = crate::string::String::new();
                    match self.cur.read_line(&mut line) {
                        Ok(0) => None,
                        Ok(_) => {
                            if line.ends_with('\n') {
                                line.pop();
                                if line.ends_with('\r') {
                                    line.pop();
                                }
                            }
                            Some(Ok(line))
                        }
                        Err(e) => Some(Err(e)),
                    }
                }
            }
        )* };
    }
    cursor_read_impl! {
        [] crate::vec::Vec<u8>, v => v.as_slice();
        ['a] &'a crate::vec::Vec<u8>, v => v.as_slice();
        ['a] &'a mut crate::vec::Vec<u8>, v => v.as_slice();
        ['a] &'a [u8], v => *v;
        ['a] &'a mut [u8], v => &v[..];
        [const N: usize] [u8; N], v => &v[..];
        ['a, const N: usize] &'a [u8; N], v => &v[..];
        [] crate::string::String, v => v.as_bytes();
        ['a] &'a str, v => v.as_bytes();
    }

    macro_rules! cursor_write_impl {
        ($([$($g:tt)*] $t:ty, $i:ident, $pos:ident, $buf:ident => $e:expr;)*) => { $(
            impl<$($g)*> Cursor<$t> {
                pub fn write(&mut self, buf: &[u8]) -> crate::io::Result<usize> {
                    let $pos = self.pos as usize;
                    let $buf = buf;
                    let $i = &mut self.inner;
                    let n: usize = $e;
                    self.pos += n as u64;
                    Ok(n)
                }
                pub fn write_all(&mut self, buf: &[u8]) -> crate::io::Result<()> {
                    let n = self.write(buf)?;
                    if n < buf.len() {
                        return Err(Error::new(ErrorKind::WriteZero, "failed to write whole buffer"));
                    }
                    Ok(())
                }
            }
        )* };
    }
    fn vec_write(v: &mut crate::vec::Vec<u8>, pos: usize, buf: &[u8]) -> usize {
        if pos > v.len() {
            v.resize(pos, 0);
        }
        let over = crate::cmp::min(v.len() - pos, buf.len());
        v[pos..pos + over].copy_from_slice(&buf[..over]);
        v.extend_from_slice(&buf[over..]);
        buf.len()
    }
    fn slice_write(s: &mut [u8], pos: usize, buf: &[u8]) -> usize {
        let pos = crate::cmp::min(pos, s.len());
        let n = crate::cmp::min(s.len() - pos, buf.len());
        s[pos..pos + n].copy_from_slice(&buf[..n]);
        n
    }
    cursor_write_impl! {
        [] crate::vec::Vec<u8>, v, p, b => vec_write(v, p, b);
        ['a] &'a mut crate::vec::Vec<u8>, v, p, b => vec_write(v, p, b);
        ['a] &'a mut [u8], v, p, b => slice_write(v, p, b);
        [const N: usize] [u8; N], v, p, b => slice_write(&mut v[..], p, b);
    }
    // BinaryHeap<T> in the native backend is a Vec<T> kept in std's max-heap
    // order (MIR types it as a Vec flagged `Heap`; the interpreter has a
    // native heap and never calls these). These are the standard library's
    // sift algorithms: a hole moving through the heap is a sequence of
    // swaps here, so iter / Debug / into_vec orders match rustc's exactly.
    pub fn heap_sift_up<T: Ord>(h: &mut crate::vec::Vec<T>, start: usize, mut pos: usize) -> usize {
        while pos > start {
            let parent = (pos - 1) / 2;
            if h[pos] <= h[parent] {
                break;
            }
            h.swap(pos, parent);
            pos = parent;
        }
        pos
    }
    pub fn heap_sift_down_range<T: Ord>(h: &mut crate::vec::Vec<T>, mut pos: usize, end: usize) {
        let mut child = 2 * pos + 1;
        while end >= 2 && child <= end - 2 {
            if h[child] <= h[child + 1] {
                child += 1;
            }
            if h[pos] >= h[child] {
                return;
            }
            h.swap(pos, child);
            pos = child;
            child = 2 * pos + 1;
        }
        if end >= 1 && child == end - 1 && h[pos] < h[child] {
            h.swap(pos, child);
        }
    }
    pub fn heap_sift_down_to_bottom<T: Ord>(h: &mut crate::vec::Vec<T>, mut pos: usize) {
        let end = h.len();
        let start = pos;
        let mut child = 2 * pos + 1;
        while end >= 2 && child <= end - 2 {
            if h[child] <= h[child + 1] {
                child += 1;
            }
            h.swap(pos, child);
            pos = child;
            child = 2 * pos + 1;
        }
        if end >= 1 && child == end - 1 {
            h.swap(pos, child);
            pos = child;
        }
        heap_sift_up(h, start, pos);
    }
    pub fn heap_rebuild<T: Ord>(h: &mut crate::vec::Vec<T>) {
        let mut n = h.len() / 2;
        while n > 0 {
            n -= 1;
            let end = h.len();
            heap_sift_down_range(h, n, end);
        }
    }
    // Rebuild assuming h[0..start] is still a proper heap.
    pub fn heap_rebuild_tail<T: Ord>(h: &mut crate::vec::Vec<T>, start: usize) {
        let len = h.len();
        if start == len {
            return;
        }
        let tail_len = len - start;
        let mut log2 = 0usize;
        let mut x = start;
        while x > 1 {
            x >>= 1;
            log2 += 1;
        }
        let better_to_rebuild = if start < tail_len {
            true
        } else if len <= 2048 {
            2 * len < tail_len * log2
        } else {
            2 * len < tail_len * 11
        };
        if better_to_rebuild {
            heap_rebuild(h);
        } else {
            let mut i = start;
            while i < len {
                heap_sift_up(h, 0, i);
                i += 1;
            }
        }
    }
    pub fn heap_push<T: Ord>(h: &mut crate::vec::Vec<T>, item: T) {
        let old_len = h.len();
        h.push(item);
        heap_sift_up(h, 0, old_len);
    }
    pub fn heap_pop<T: Ord>(h: &mut crate::vec::Vec<T>) -> Option<T> {
        let n = h.len();
        if n == 0 {
            return None;
        }
        h.swap(0, n - 1);
        let item = h.pop();
        if h.len() > 0 {
            heap_sift_down_to_bottom(h, 0);
        }
        item
    }
    // Sorts the heap's backing vec ascending in place (into_sorted_vec).
    pub fn heap_into_sorted<T: Ord>(h: &mut crate::vec::Vec<T>) {
        let mut end = h.len();
        while end > 1 {
            end -= 1;
            h.swap(0, end);
            heap_sift_down_range(h, 0, end);
        }
    }
    pub fn heap_append<T: Ord>(a: &mut crate::vec::Vec<T>, b: &mut crate::vec::Vec<T>) {
        if a.len() < b.len() {
            crate::mem::swap(a, b);
        }
        let start = a.len();
        a.append(b);
        heap_rebuild_tail(a, start);
    }
    // The guard of BinaryHeap::peek_mut: the root is sifted down again on
    // drop when it was handed out mutably.
    pub struct PeekMut<'a, T: Ord> {
        heap: &'a mut crate::vec::Vec<T>,
        dirty: bool,
    }
    impl<'a, T: Ord> crate::ops::Deref for PeekMut<'a, T> {
        type Target = T;
        fn deref(&self) -> &T {
            &self.heap[0]
        }
    }
    impl<'a, T: Ord> crate::ops::DerefMut for PeekMut<'a, T> {
        fn deref_mut(&mut self) -> &mut T {
            self.dirty = true;
            &mut self.heap[0]
        }
    }
    impl<'a, T: Ord> crate::ops::Drop for PeekMut<'a, T> {
        fn drop(&mut self) {
            if self.dirty {
                let end = self.heap.len();
                heap_sift_down_range(&mut *self.heap, 0, end);
            }
        }
    }
    pub fn heap_peek_pop<'a, T: Ord>(mut this: PeekMut<'a, T>) -> T {
        this.dirty = false;
        heap_pop(&mut *this.heap).unwrap()
    }

    // std::cell::OnceCell for the native backend.
    pub struct OnceCell<T> {
        inner: crate::cell::UnsafeCell<Option<T>>,
    }
    struct OnceCellUninit;
    impl crate::fmt::Debug for OnceCellUninit {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            f.write_str("<uninit>")
        }
    }
    impl<T> OnceCell<T> {
        pub const fn new() -> OnceCell<T> {
            OnceCell { inner: crate::cell::UnsafeCell::new(None) }
        }
        pub fn get(&self) -> Option<&T> {
            unsafe { (*self.inner.get()).as_ref() }
        }
        pub fn get_mut(&mut self) -> Option<&mut T> {
            self.inner.get_mut().as_mut()
        }
        pub fn set(&self, value: T) -> Result<(), T> {
            if self.get().is_some() {
                return Err(value);
            }
            unsafe {
                *self.inner.get() = Some(value);
            }
            Ok(())
        }
        pub fn get_or_init<F: FnOnce() -> T>(&self, f: F) -> &T {
            if let Some(v) = self.get() {
                return v;
            }
            let v = f();
            unsafe {
                *self.inner.get() = Some(v);
            }
            self.get().unwrap()
        }
        pub fn take(&mut self) -> Option<T> {
            unsafe { (*self.inner.get()).take() }
        }
        pub fn into_inner(self) -> Option<T> {
            self.inner.into_inner()
        }
    }
    impl<T> Default for OnceCell<T> {
        fn default() -> OnceCell<T> {
            OnceCell::new()
        }
    }
    impl<T: Clone> Clone for OnceCell<T> {
        fn clone(&self) -> OnceCell<T> {
            let c = OnceCell::new();
            if let Some(v) = self.get() {
                let _ = c.set(v.clone());
            }
            c
        }
    }
    impl<T: PartialEq> PartialEq for OnceCell<T> {
        fn eq(&self, other: &OnceCell<T>) -> bool {
            self.get() == other.get()
        }
    }
    impl<T: crate::fmt::Debug> crate::fmt::Debug for OnceCell<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            let mut d = f.debug_tuple("OnceCell");
            match self.get() {
                Some(v) => d.field(v),
                None => d.field(&OnceCellUninit),
            };
            d.finish()
        }
    }

    // ---- std::thread for the native backend ----
    #[derive(Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Debug)]
    pub struct ThreadId(u64);
    #[derive(Clone)]
    pub struct Thread {
        tid: u64,
        id: u64,
        name: Option<&'static str>,
    }
    impl Thread {
        pub fn id(&self) -> ThreadId {
            ThreadId(self.id)
        }
        pub fn name(&self) -> Option<&str> {
            self.name
        }
        pub fn unpark(&self) {
            crate::thread::__gr_unpark(self.tid)
        }
    }
    impl crate::fmt::Debug for Thread {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            f.debug_struct("Thread").field("id", &ThreadId(self.id)).field("name", &self.name).finish_non_exhaustive()
        }
    }
    pub struct Builder {
        name: Option<String>,
    }
    impl Builder {
        pub fn new() -> Builder {
            Builder { name: None }
        }
        pub fn name(mut self, name: String) -> Builder {
            self.name = Some(name);
            self
        }
        pub fn stack_size(self, _size: usize) -> Builder {
            self
        }
        pub fn spawn<F: FnOnce() -> T + Send + 'static, T: Send + 'static>(self, f: F) -> Result<crate::thread::JoinHandle<T>, crate::io::Error> {
            if let Some(n) = &self.name {
                crate::thread::__gr_set_name(n.as_str());
            }
            // A closure around f: F may be a `Box<dyn FnOnce() -> T + Send>`
            // (crossbeam-utils' scoped spawn), which native spawn takes as a closure.
            Ok(crate::thread::spawn(move || f()))
        }
    }
    pub struct Scope {
        reg: usize,
    }
    impl Scope {
        pub fn spawn<F: FnOnce() -> T + Send, T: Send>(&self, f: F) -> crate::thread::JoinHandle<T> {
            let h = crate::thread::spawn(f);
            crate::thread::__gr_scope_register(self.reg, &h);
            h
        }
    }
    pub fn thread_scope<F: FnOnce(&Scope) -> T, T>(f: F) -> T {
        let s = Scope { reg: crate::thread::__gr_scope_new() };
        let r = f(&s);
        crate::thread::__gr_scope_finish(s.reg);
        r
    }

    // ---- std::sync primitives for the native backend ----
    #[derive(Clone, Copy, PartialEq, Eq, Debug)]
    pub struct WaitTimeoutResult(bool);
    impl WaitTimeoutResult {
        pub fn timed_out(&self) -> bool {
            self.0
        }
    }
    pub struct Condvar {
        seq: crate::sync::atomic::AtomicU32,
    }
    impl Condvar {
        pub const fn new() -> Condvar {
            Condvar { seq: crate::sync::atomic::AtomicU32::new(0) }
        }
        pub fn notify_one(&self) {
            self.notify_all()
        }
        pub fn notify_all(&self) {
            self.seq.fetch_add(1, crate::sync::atomic::Ordering::SeqCst);
            crate::thread::__gr_park_wake(&self.seq);
        }
        pub fn wait<'a, T>(&self, mut guard: crate::sync::MutexGuard<'a, T>) -> Result<crate::sync::MutexGuard<'a, T>, crate::sync::PoisonError<crate::sync::MutexGuard<'a, T>>> {
            let s = self.seq.load(crate::sync::atomic::Ordering::SeqCst);
            crate::thread::__gr_guard_unlock(&mut guard);
            crate::thread::__gr_park_wait(&self.seq, s, -1.0);
            crate::thread::__gr_guard_relock(&mut guard);
            Ok(guard)
        }
        pub fn wait_while<'a, T, F: FnMut(&mut T) -> bool>(&self, mut guard: crate::sync::MutexGuard<'a, T>, mut condition: F) -> Result<crate::sync::MutexGuard<'a, T>, crate::sync::PoisonError<crate::sync::MutexGuard<'a, T>>> {
            while condition(&mut *guard) {
                guard = self.wait(guard).unwrap();
            }
            Ok(guard)
        }
        pub fn wait_timeout<'a, T>(&self, mut guard: crate::sync::MutexGuard<'a, T>, dur: crate::time::Duration) -> Result<(crate::sync::MutexGuard<'a, T>, WaitTimeoutResult), crate::sync::PoisonError<(crate::sync::MutexGuard<'a, T>, WaitTimeoutResult)>> {
            let s = self.seq.load(crate::sync::atomic::Ordering::SeqCst);
            crate::thread::__gr_guard_unlock(&mut guard);
            let timed_out = crate::thread::__gr_park_wait(&self.seq, s, dur.as_secs_f64());
            crate::thread::__gr_guard_relock(&mut guard);
            Ok((guard, WaitTimeoutResult(timed_out)))
        }
        pub fn wait_timeout_while<'a, T, F: FnMut(&mut T) -> bool>(&self, mut guard: crate::sync::MutexGuard<'a, T>, dur: crate::time::Duration, mut condition: F) -> Result<(crate::sync::MutexGuard<'a, T>, WaitTimeoutResult), crate::sync::PoisonError<(crate::sync::MutexGuard<'a, T>, WaitTimeoutResult)>> {
            let start = crate::time::Instant::now();
            loop {
                if !condition(&mut *guard) {
                    return Ok((guard, WaitTimeoutResult(false)));
                }
                let left = dur.as_secs_f64() - start.elapsed().as_secs_f64();
                if left <= 0.0 {
                    return Ok((guard, WaitTimeoutResult(true)));
                }
                let s = self.seq.load(crate::sync::atomic::Ordering::SeqCst);
                crate::thread::__gr_guard_unlock(&mut guard);
                crate::thread::__gr_park_wait(&self.seq, s, left);
                crate::thread::__gr_guard_relock(&mut guard);
            }
        }
    }
    impl crate::fmt::Debug for Condvar {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            f.debug_struct("Condvar").finish_non_exhaustive()
        }
    }
    #[derive(Debug)]
    pub struct BarrierWaitResult {
        is_leader: bool,
    }
    impl BarrierWaitResult {
        pub fn is_leader(&self) -> bool {
            self.is_leader
        }
    }
    pub struct Barrier {
        state: crate::sync::Mutex<(usize, usize)>,
        cvar: Condvar,
        n: usize,
    }
    impl Barrier {
        pub fn new(n: usize) -> Barrier {
            Barrier { state: crate::sync::Mutex::new((0, 0)), cvar: Condvar::new(), n }
        }
        pub fn wait(&self) -> BarrierWaitResult {
            let mut g = self.state.lock().unwrap();
            let generation = g.1;
            g.0 += 1;
            if g.0 < self.n {
                while generation == g.1 {
                    g = self.cvar.wait(g).unwrap();
                }
                BarrierWaitResult { is_leader: false }
            } else {
                g.0 = 0;
                g.1 = g.1.wrapping_add(1);
                self.cvar.notify_all();
                BarrierWaitResult { is_leader: true }
            }
        }
    }
    impl crate::fmt::Debug for Barrier {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            f.debug_struct("Barrier").finish_non_exhaustive()
        }
    }
    pub struct Once {
        state: crate::sync::atomic::AtomicU32,
    }
    impl Once {
        pub const fn new() -> Once {
            Once { state: crate::sync::atomic::AtomicU32::new(0) }
        }
        pub fn is_completed(&self) -> bool {
            self.state.load(crate::sync::atomic::Ordering::SeqCst) == 2
        }
        pub fn call_once<F: FnOnce()>(&self, f: F) {
            if self.state.compare_exchange(0, 1, crate::sync::atomic::Ordering::SeqCst, crate::sync::atomic::Ordering::SeqCst).is_ok() {
                f();
                self.state.store(2, crate::sync::atomic::Ordering::SeqCst);
                crate::thread::__gr_park_wake(&self.state);
            } else {
                while self.state.load(crate::sync::atomic::Ordering::SeqCst) != 2 {
                    crate::thread::__gr_park_wait(&self.state, 1, 0.001);
                }
            }
        }
    }
    impl crate::fmt::Debug for Once {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            f.debug_struct("Once").finish_non_exhaustive()
        }
    }
    pub struct OnceLock<T> {
        once: Once,
        value: crate::cell::UnsafeCell<Option<T>>,
    }
    impl<T> OnceLock<T> {
        pub const fn new() -> OnceLock<T> {
            OnceLock { once: Once::new(), value: crate::cell::UnsafeCell::new(None) }
        }
        pub fn get(&self) -> Option<&T> {
            if self.once.is_completed() {
                unsafe { (*self.value.get()).as_ref() }
            } else {
                None
            }
        }
        pub fn get_mut(&mut self) -> Option<&mut T> {
            self.value.get_mut().as_mut()
        }
        pub fn set(&self, value: T) -> Result<(), T> {
            let mut value = Some(value);
            self.once.call_once(|| unsafe {
                *self.value.get() = value.take();
            });
            match value {
                None => Ok(()),
                Some(v) => Err(v),
            }
        }
        pub fn get_or_init<F: FnOnce() -> T>(&self, f: F) -> &T {
            self.once.call_once(|| unsafe {
                *self.value.get() = Some(f());
            });
            self.get().unwrap()
        }
        pub fn take(&mut self) -> Option<T> {
            self.once = Once::new();
            self.value.get_mut().take()
        }
        pub fn into_inner(self) -> Option<T> {
            self.value.into_inner()
        }
    }
    impl<T> Default for OnceLock<T> {
        fn default() -> OnceLock<T> {
            OnceLock::new()
        }
    }
    impl<T> crate::convert::From<T> for OnceLock<T> {
        fn from(value: T) -> OnceLock<T> {
            let cell = OnceLock::new();
            let _ = cell.set(value);
            cell
        }
    }
    impl<T: Clone> Clone for OnceLock<T> {
        fn clone(&self) -> OnceLock<T> {
            let cell = OnceLock::new();
            if let Some(v) = self.get() {
                let _ = cell.set(v.clone());
            }
            cell
        }
    }
    impl<T: PartialEq> PartialEq for OnceLock<T> {
        fn eq(&self, other: &OnceLock<T>) -> bool {
            self.get() == other.get()
        }
    }
    impl<T: Eq> Eq for OnceLock<T> {}
    impl<T: crate::fmt::Debug> crate::fmt::Debug for OnceLock<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter<'_>) -> crate::fmt::Result {
            let mut d = f.debug_tuple("OnceLock");
            match self.get() {
                Some(v) => d.field(v),
                None => d.field(&OnceCellUninit),
            };
            d.finish()
        }
    }

    // ---- std::sync::mpsc receiver iterators ----
    pub struct RecvIter<'a, T> {
        rx: &'a crate::sync::mpsc::Receiver<T>,
    }
    impl<'a, T> Iterator for RecvIter<'a, T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.rx.recv().ok()
        }
    }
    pub struct RecvTryIter<'a, T> {
        rx: &'a crate::sync::mpsc::Receiver<T>,
    }
    impl<'a, T> Iterator for RecvTryIter<'a, T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.rx.try_recv().ok()
        }
    }
    pub struct RecvIntoIter<T> {
        rx: crate::sync::mpsc::Receiver<T>,
    }
    impl<T> Iterator for RecvIntoIter<T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.rx.recv().ok()
        }
    }
    impl<T> crate::sync::mpsc::Receiver<T> {
        pub fn iter(&self) -> RecvIter<'_, T> {
            RecvIter { rx: self }
        }
        pub fn try_iter(&self) -> RecvTryIter<'_, T> {
            RecvTryIter { rx: self }
        }
    }
    impl<T> IntoIterator for crate::sync::mpsc::Receiver<T> {
        type Item = T;
        type IntoIter = RecvIntoIter<T>;
        fn into_iter(self) -> RecvIntoIter<T> {
            RecvIntoIter { rx: self }
        }
    }
    impl<'a, T> IntoIterator for &'a crate::sync::mpsc::Receiver<T> {
        type Item = T;
        type IntoIter = RecvIter<'a, T>;
        fn into_iter(self) -> RecvIter<'a, T> {
            RecvIter { rx: self }
        }
    }
}
pub mod alloc {
    #[derive(Clone, Copy, PartialEq, Eq, Hash)]
    pub struct Layout {
        size: usize,
        align: crate::num::NonZero<usize>,
    }
    impl Layout {
        pub const fn new<T>() -> Layout {
            unsafe { Layout::from_size_align_unchecked(crate::mem::size_of::<T>(), crate::mem::align_of::<T>()) }
        }
        pub fn for_value<T: ?Sized>(t: &T) -> Layout {
            unsafe { Layout::from_size_align_unchecked(crate::mem::size_of_val(t), crate::mem::align_of_val(t)) }
        }
        pub const fn from_size_align(size: usize, align: usize) -> Result<Layout, LayoutError> {
            if align == 0 || !align.is_power_of_two() || size > isize::MAX as usize - (align - 1) {
                return Err(LayoutError);
            }
            Ok(unsafe { Layout::from_size_align_unchecked(size, align) })
        }
        pub const unsafe fn from_size_align_unchecked(size: usize, align: usize) -> Layout {
            Layout { size, align: crate::num::NonZero::new_unchecked(align) }
        }
        pub const fn size(&self) -> usize {
            self.size
        }
        pub const fn align(&self) -> usize {
            self.align.get()
        }
        pub fn array<T>(n: usize) -> Result<Layout, LayoutError> {
            match crate::mem::size_of::<T>().checked_mul(n) {
                Some(size) => Layout::from_size_align(size, crate::mem::align_of::<T>()),
                None => Err(LayoutError),
            }
        }
        pub fn pad_to_align(&self) -> Layout {
            let a = self.align();
            unsafe { Layout::from_size_align_unchecked((self.size + a - 1) / a * a, a) }
        }
        pub fn align_to(&self, align: usize) -> Result<Layout, LayoutError> {
            Layout::from_size_align(self.size, if align > self.align() { align } else { self.align() })
        }
    }
    impl crate::fmt::Debug for Layout {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            write!(f, "Layout {{ size: {}, align: {} (1 << {}) }}", self.size, self.align(), self.align().trailing_zeros())
        }
    }
    #[derive(Clone, PartialEq, Eq, Debug)]
    pub struct LayoutError;
    impl crate::fmt::Display for LayoutError {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.write_str("invalid parameters to Layout::from_size_align")
        }
    }
    pub fn handle_alloc_error(layout: Layout) -> ! {
        crate::eprintln!("memory allocation of {} bytes failed", layout.size());
        crate::process::abort()
    }
    pub unsafe trait GlobalAlloc {
        unsafe fn alloc(&self, layout: Layout) -> *mut u8;
        unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout);
        unsafe fn alloc_zeroed(&self, layout: Layout) -> *mut u8 {
            let size = layout.size();
            let ptr = unsafe { self.alloc(layout) };
            if !ptr.is_null() {
                unsafe { crate::ptr::write_bytes(ptr, 0, size) };
            }
            ptr
        }
        unsafe fn realloc(&self, ptr: *mut u8, layout: Layout, new_size: usize) -> *mut u8 {
            let new_layout = unsafe { Layout::from_size_align_unchecked(new_size, layout.align()) };
            let new_ptr = unsafe { self.alloc(new_layout) };
            if !new_ptr.is_null() {
                let n = if layout.size() < new_size { layout.size() } else { new_size };
                unsafe {
                    crate::ptr::copy_nonoverlapping(ptr, new_ptr, n);
                    self.dealloc(ptr, layout);
                }
            }
            new_ptr
        }
    }
    #[derive(Clone, Copy, Default, Debug)]
    pub struct System;
    unsafe impl GlobalAlloc for System {
        unsafe fn alloc(&self, layout: Layout) -> *mut u8 {
            unsafe { crate::alloc::alloc(layout) }
        }
        unsafe fn alloc_zeroed(&self, layout: Layout) -> *mut u8 {
            unsafe { crate::alloc::alloc_zeroed(layout) }
        }
        unsafe fn dealloc(&self, ptr: *mut u8, layout: Layout) {
            unsafe { crate::alloc::dealloc(ptr, layout) }
        }
        unsafe fn realloc(&self, ptr: *mut u8, layout: Layout, new_size: usize) -> *mut u8 {
            unsafe { crate::alloc::realloc(ptr, layout, new_size) }
        }
    }
}
pub mod num {
    #[derive(Clone, Copy, PartialEq, Eq, Debug)]
    pub enum IntErrorKind {
        Empty,
        InvalidDigit,
        PosOverflow,
        NegOverflow,
        Zero,
    }
    #[derive(Clone, Copy, PartialEq, Eq, Debug)]
    pub enum FpCategory {
        Nan,
        Infinite,
        Zero,
        Subnormal,
        Normal,
    }
    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
    pub struct NonZero<T>(T);
    impl<T: Copy + PartialEq + Default> NonZero<T> {
        pub const fn new(n: T) -> Option<Self> {
            if n == T::default() { None } else { Some(NonZero(n)) }
        }
        pub const unsafe fn new_unchecked(n: T) -> Self {
            NonZero(n)
        }
        pub const fn get(self) -> T {
            self.0
        }
    }
    impl<T: crate::fmt::Debug> crate::fmt::Debug for NonZero<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            crate::fmt::Debug::fmt(&self.0, f)
        }
    }
    impl<T: crate::fmt::Display> crate::fmt::Display for NonZero<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            crate::fmt::Display::fmt(&self.0, f)
        }
    }
    macro_rules! nonzero_bits_impl {
        ($($t:ty)*) => { $(
            impl NonZero<$t> {
                pub const fn leading_zeros(self) -> u32 { self.0.leading_zeros() }
                pub const fn trailing_zeros(self) -> u32 { self.0.trailing_zeros() }
            }
        )* };
    }
    nonzero_bits_impl! { u8 u16 u32 u64 u128 usize i8 i16 i32 i64 i128 isize }
    macro_rules! nonzero_unsigned_impl {
        ($($t:ty)*) => { $(
            impl NonZero<$t> {
                pub const fn count_ones(self) -> NonZero<u32> { NonZero(self.0.count_ones()) }
                pub const fn is_power_of_two(self) -> bool { self.0.is_power_of_two() }
                pub const fn ilog2(self) -> u32 { self.0.ilog2() }
                pub const fn ilog10(self) -> u32 { self.0.ilog10() }
            }
        )* };
    }
    nonzero_unsigned_impl! { u8 u16 u32 u64 u128 usize }
    pub type NonZeroU8 = NonZero<u8>;
    pub type NonZeroU16 = NonZero<u16>;
    pub type NonZeroU32 = NonZero<u32>;
    pub type NonZeroU64 = NonZero<u64>;
    pub type NonZeroU128 = NonZero<u128>;
    pub type NonZeroUsize = NonZero<usize>;
    pub type NonZeroI8 = NonZero<i8>;
    pub type NonZeroI16 = NonZero<i16>;
    pub type NonZeroI32 = NonZero<i32>;
    pub type NonZeroI64 = NonZero<i64>;
    pub type NonZeroI128 = NonZero<i128>;
    pub type NonZeroIsize = NonZero<isize>;
}
pub mod collections {
    pub mod hash_map {
        pub use super::HashMap;

        pub enum Entry<K, V> {
            Occupied(OccupiedEntry<K, V>),
            Vacant(VacantEntry<K, V>),
        }

        impl<K, V> Entry<K, V> {
            pub fn or_insert(self, default: V) -> &mut V {
                match self {
                    Entry::Occupied(e) => e.into_mut(),
                    Entry::Vacant(e) => e.insert(default),
                }
            }
            pub fn or_insert_with<F: FnOnce() -> V>(self, default: F) -> &mut V {
                match self {
                    Entry::Occupied(e) => e.into_mut(),
                    Entry::Vacant(e) => e.insert(default()),
                }
            }
            pub fn or_insert_with_key<F: FnOnce(&K) -> V>(self, default: F) -> &mut V {
                match self {
                    Entry::Occupied(e) => e.into_mut(),
                    Entry::Vacant(e) => {
                        let v = default(e.key());
                        e.insert(v)
                    }
                }
            }
            pub fn or_default(self) -> &mut V {
                match self {
                    Entry::Occupied(e) => e.into_mut(),
                    Entry::Vacant(e) => e.insert_default(),
                }
            }
            pub fn and_modify<F: FnOnce(&mut V)>(self, f: F) -> Entry<K, V> {
                match self {
                    Entry::Occupied(mut e) => {
                        f(e.get_mut());
                        Entry::Occupied(e)
                    }
                    Entry::Vacant(e) => Entry::Vacant(e),
                }
            }
            pub fn key(&self) -> &K {
                match self {
                    Entry::Occupied(e) => e.key(),
                    Entry::Vacant(e) => e.key(),
                }
            }
        }
    }
    pub mod btree_map {
        pub use super::BTreeMap;
        pub use super::hash_map::{Entry, OccupiedEntry, VacantEntry};
    }
    pub mod hash_set { pub use super::HashSet; }
    pub mod btree_set { pub use super::BTreeSet; }
    pub mod vec_deque { pub use super::VecDeque; }
    pub mod linked_list { pub use super::LinkedList; }
    pub mod binary_heap { pub use super::BinaryHeap; }

    /// The error `try_reserve` returns. Allocation itself never fails here:
    /// the only kind produced is a capacity beyond `isize::MAX` bytes.
    #[derive(Clone, PartialEq, Eq, Debug)]
    pub struct TryReserveError {
        kind: TryReserveErrorKind,
    }
    #[derive(Clone, PartialEq, Eq, Debug)]
    pub enum TryReserveErrorKind {
        CapacityOverflow,
    }
    impl crate::fmt::Display for TryReserveError {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.write_str("memory allocation failed because the computed capacity exceeded the collection's maximum")
        }
    }
    impl crate::error::Error for TryReserveError {}
}
pub mod sync {
    pub mod atomic {
        #[derive(Clone, Copy, PartialEq, Eq, Debug, Hash)]
        pub enum Ordering {
            Relaxed,
            Release,
            Acquire,
            AcqRel,
            SeqCst,
        }
        // The interpreter's atomics are sequentially consistent already;
        // native builds lower these to C11 fences.
        pub fn fence(_order: Ordering) {}
        pub fn compiler_fence(_order: Ordering) {}
        // Deprecated initializers (still used by older crates, e.g. autocfg).
        pub const ATOMIC_BOOL_INIT: AtomicBool = AtomicBool::new(false);
        pub const ATOMIC_ISIZE_INIT: AtomicIsize = AtomicIsize::new(0);
        pub const ATOMIC_USIZE_INIT: AtomicUsize = AtomicUsize::new(0);
    }
    pub mod mpsc {
        #[derive(Clone, Copy, PartialEq, Eq, Debug)]
        pub struct RecvError;
        impl crate::fmt::Display for RecvError {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                f.write_str("receiving on a closed channel")
            }
        }
        impl crate::error::Error for RecvError {}

        #[derive(Clone, Copy, PartialEq, Eq)]
        pub struct SendError<T>(pub T);
        impl<T> crate::fmt::Debug for SendError<T> {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                f.debug_struct("SendError").finish_non_exhaustive()
            }
        }
        impl<T> crate::fmt::Display for SendError<T> {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                f.write_str("sending on a closed channel")
            }
        }
        impl<T> crate::error::Error for SendError<T> {}

        #[derive(Clone, Copy, PartialEq, Eq, Debug)]
        pub enum TryRecvError {
            Empty,
            Disconnected,
        }
        impl crate::fmt::Display for TryRecvError {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                match self {
                    TryRecvError::Empty => f.write_str("receiving on an empty channel"),
                    TryRecvError::Disconnected => f.write_str("receiving on a closed channel"),
                }
            }
        }
        impl crate::error::Error for TryRecvError {}

        #[derive(Clone, Copy, PartialEq, Eq, Debug)]
        pub enum RecvTimeoutError {
            Timeout,
            Disconnected,
        }
        impl crate::fmt::Display for RecvTimeoutError {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                match self {
                    RecvTimeoutError::Timeout => f.write_str("timed out waiting on channel"),
                    RecvTimeoutError::Disconnected => f.write_str("channel is empty and sending half is closed"),
                }
            }
        }
        impl crate::error::Error for RecvTimeoutError {}

        #[derive(Clone, Copy, PartialEq, Eq)]
        pub enum TrySendError<T> {
            Full(T),
            Disconnected(T),
        }
        impl<T> crate::fmt::Debug for TrySendError<T> {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                match self {
                    TrySendError::Full(_) => f.write_str("TrySendError::Full(..)"),
                    TrySendError::Disconnected(_) => f.write_str("TrySendError::Disconnected(..)"),
                }
            }
        }
        impl<T> crate::fmt::Display for TrySendError<T> {
            fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
                match self {
                    TrySendError::Full(_) => f.write_str("sending on a full channel"),
                    TrySendError::Disconnected(_) => f.write_str("sending on a closed channel"),
                }
            }
        }
        impl<T> crate::error::Error for TrySendError<T> {}
    }

    pub type LockResult<G> = Result<G, PoisonError<G>>;
    pub type TryLockResult<G> = Result<G, TryLockError<G>>;

    pub struct PoisonError<T> {
        guard: T,
    }
    impl<T> PoisonError<T> {
        pub fn new(guard: T) -> PoisonError<T> { PoisonError { guard } }
        pub fn into_inner(self) -> T { self.guard }
        pub fn get_ref(&self) -> &T { &self.guard }
        pub fn get_mut(&mut self) -> &mut T { &mut self.guard }
    }
    impl<T> crate::fmt::Debug for PoisonError<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("PoisonError").finish_non_exhaustive()
        }
    }
    impl<T> crate::fmt::Display for PoisonError<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.write_str("poisoned lock: another task failed inside")
        }
    }
    impl<T> crate::error::Error for PoisonError<T> {}

    pub enum TryLockError<T> {
        Poisoned(PoisonError<T>),
        WouldBlock,
    }
    impl<T> crate::fmt::Debug for TryLockError<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            match self {
                TryLockError::Poisoned(_) => f.write_str("Poisoned(..)"),
                TryLockError::WouldBlock => f.write_str("WouldBlock"),
            }
        }
    }
    impl<T> crate::fmt::Display for TryLockError<T> {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            match self {
                TryLockError::Poisoned(_) => f.write_str("poisoned lock: another task failed inside"),
                TryLockError::WouldBlock => f.write_str("try_lock failed because the operation would block"),
            }
        }
    }
    impl<T> crate::error::Error for TryLockError<T> {}
}
pub mod thread {
    /// LocalKey::try_with's error (the key was already destroyed).
    #[derive(Clone, Copy, PartialEq, Eq)]
    pub struct AccessError;
    impl crate::fmt::Debug for AccessError {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.debug_struct("AccessError").finish_non_exhaustive()
        }
    }
    impl crate::fmt::Display for AccessError {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.write_str("already destroyed")
        }
    }
    impl crate::error::Error for AccessError {}
    /// A joined thread's result: the panic payload is a `Box<dyn Any + Send>`.
    pub type Result<T> = crate::result::Result<T, Box<dyn crate::any::Any + Send + 'static>>;
}
pub mod time {}
pub mod env {
    #[derive(Clone, PartialEq, Eq, Debug)]
    pub enum VarError {
        NotPresent,
        NotUnicode(String),
    }
    impl crate::fmt::Display for VarError {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            match self {
                VarError::NotPresent => f.write_str("environment variable not found"),
                VarError::NotUnicode(_) => f.write_str("environment variable was not valid unicode"),
            }
        }
    }
    impl crate::error::Error for VarError {}
}
pub mod panic {
    pub trait UnwindSafe {}
    pub trait RefUnwindSafe {}
    pub struct AssertUnwindSafe<T>(pub T);
}
pub mod fs {}
pub mod net {
    pub trait ToSocketAddrs {
        type Iter;
        fn to_socket_addrs(&self) -> crate::io::Result<Self::Iter>;
    }
    #[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Hash)]
    pub struct Ipv4Addr([u8; 4]);
    impl Ipv4Addr {
        pub const fn new(a: u8, b: u8, c: u8, d: u8) -> Ipv4Addr { Ipv4Addr([a, b, c, d]) }
        pub const fn octets(&self) -> [u8; 4] { self.0 }
        pub const fn from_bits(bits: u32) -> Ipv4Addr { Ipv4Addr(bits.to_be_bytes()) }
        pub const fn to_bits(self) -> u32 { u32::from_be_bytes(self.0) }
    }
    impl crate::convert::From<[u8; 4]> for Ipv4Addr {
        fn from(octets: [u8; 4]) -> Ipv4Addr { Ipv4Addr(octets) }
    }
    impl crate::convert::From<u32> for Ipv4Addr {
        fn from(ip: u32) -> Ipv4Addr { Ipv4Addr(ip.to_be_bytes()) }
    }
    impl crate::fmt::Display for Ipv4Addr {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            let [a, b, c, d] = self.0;
            write!(f, "{}.{}.{}.{}", a, b, c, d)
        }
    }
    impl crate::fmt::Debug for Ipv4Addr {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            crate::fmt::Display::fmt(self, f)
        }
    }
    #[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Hash)]
    pub struct Ipv6Addr([u8; 16]);
    impl Ipv6Addr {
        pub const fn new(a: u16, b: u16, c: u16, d: u16, e: u16, f: u16, g: u16, h: u16) -> Ipv6Addr {
            let [a0, a1] = a.to_be_bytes();
            let [b0, b1] = b.to_be_bytes();
            let [c0, c1] = c.to_be_bytes();
            let [d0, d1] = d.to_be_bytes();
            let [e0, e1] = e.to_be_bytes();
            let [f0, f1] = f.to_be_bytes();
            let [g0, g1] = g.to_be_bytes();
            let [h0, h1] = h.to_be_bytes();
            Ipv6Addr([a0, a1, b0, b1, c0, c1, d0, d1, e0, e1, f0, f1, g0, g1, h0, h1])
        }
        pub const fn octets(&self) -> [u8; 16] { self.0 }
        pub const fn segments(&self) -> [u16; 8] {
            let o = self.0;
            [
                u16::from_be_bytes([o[0], o[1]]),
                u16::from_be_bytes([o[2], o[3]]),
                u16::from_be_bytes([o[4], o[5]]),
                u16::from_be_bytes([o[6], o[7]]),
                u16::from_be_bytes([o[8], o[9]]),
                u16::from_be_bytes([o[10], o[11]]),
                u16::from_be_bytes([o[12], o[13]]),
                u16::from_be_bytes([o[14], o[15]]),
            ]
        }
        pub const fn from_bits(bits: u128) -> Ipv6Addr { Ipv6Addr(bits.to_be_bytes()) }
        pub const fn to_bits(self) -> u128 { u128::from_be_bytes(self.0) }
    }
    impl crate::convert::From<[u8; 16]> for Ipv6Addr {
        fn from(octets: [u8; 16]) -> Ipv6Addr { Ipv6Addr(octets) }
    }
    impl crate::convert::From<[u16; 8]> for Ipv6Addr {
        fn from(s: [u16; 8]) -> Ipv6Addr { Ipv6Addr::new(s[0], s[1], s[2], s[3], s[4], s[5], s[6], s[7]) }
    }
    impl crate::convert::From<u128> for Ipv6Addr {
        fn from(ip: u128) -> Ipv6Addr { Ipv6Addr(ip.to_be_bytes()) }
    }
    impl crate::fmt::Display for Ipv6Addr {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            let s = self.segments();
            if s[0] == 0 && s[1] == 0 && s[2] == 0 && s[3] == 0 && s[4] == 0 && s[5] == 0xffff {
                let o = self.0;
                return write!(f, "::ffff:{}.{}.{}.{}", o[12], o[13], o[14], o[15]);
            }
            let mut best_start: usize = 8;
            let mut best_len: usize = 0;
            let mut cur_start: usize = 0;
            let mut cur_len: usize = 0;
            let mut i: usize = 0;
            while i < 8 {
                if s[i] == 0 {
                    if cur_len == 0 { cur_start = i; }
                    cur_len += 1;
                    if cur_len > best_len {
                        best_start = cur_start;
                        best_len = cur_len;
                    }
                } else {
                    cur_len = 0;
                }
                i += 1;
            }
            if best_len < 2 {
                best_start = 8;
                best_len = 0;
            }
            let mut idx: usize = 0;
            while idx < 8 {
                if idx == best_start {
                    f.write_str("::")?;
                    idx += best_len;
                    continue;
                }
                if idx > 0 && idx != best_start + best_len {
                    f.write_str(":")?;
                }
                write!(f, "{:x}", s[idx])?;
                idx += 1;
            }
            Ok(())
        }
    }
    impl crate::fmt::Debug for Ipv6Addr {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            crate::fmt::Display::fmt(self, f)
        }
    }
    #[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
    pub enum IpAddr {
        V4(Ipv4Addr),
        V6(Ipv6Addr),
    }
    #[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
    pub struct SocketAddrV4 {
        ip: Ipv4Addr,
        port: u16,
    }
    impl SocketAddrV4 {
        pub const fn new(ip: Ipv4Addr, port: u16) -> SocketAddrV4 { SocketAddrV4 { ip, port } }
        pub const fn ip(&self) -> &Ipv4Addr { &self.ip }
        pub const fn port(&self) -> u16 { self.port }
    }
    #[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
    pub struct SocketAddrV6 {
        ip: Ipv6Addr,
        port: u16,
    }
    impl SocketAddrV6 {
        pub const fn new(ip: Ipv6Addr, port: u16, _flowinfo: u32, _scope_id: u32) -> SocketAddrV6 { SocketAddrV6 { ip, port } }
        pub const fn ip(&self) -> &Ipv6Addr { &self.ip }
        pub const fn port(&self) -> u16 { self.port }
    }
    #[derive(Copy, Clone, PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
    pub enum SocketAddr {
        V4(SocketAddrV4),
        V6(SocketAddrV6),
    }
    #[derive(Clone, PartialEq, Eq, Debug)]
    pub struct AddrParseError(pub ());
    impl crate::fmt::Display for AddrParseError {
        fn fmt(&self, f: &mut crate::fmt::Formatter) -> crate::fmt::Result {
            f.write_str("invalid IP address syntax")
        }
    }
    impl crate::error::Error for AddrParseError {}
    #[derive(Copy, Clone, PartialEq, Eq, Debug)]
    pub enum Shutdown { Read, Write, Both }
}
pub mod char {}
pub mod f32 {
    pub mod consts {}
}
pub mod f64 {
    pub mod consts {}
}
pub mod ffi {
    pub type c_char = i8;
    pub type c_schar = i8;
    pub type c_uchar = u8;
    pub type c_short = i16;
    pub type c_ushort = u16;
    pub type c_int = i32;
    pub type c_uint = u32;
    pub type c_long = i64;
    pub type c_ulong = u64;
    pub type c_longlong = i64;
    pub type c_ulonglong = u64;
    pub type c_float = f32;
    pub type c_double = f64;
    pub enum c_void {
        __variant1,
        __variant2,
    }
}
pub mod os {
    pub mod raw {
        pub use crate::ffi::{
            c_char, c_double, c_float, c_int, c_long, c_longlong, c_schar, c_short, c_uchar, c_uint, c_ulong,
            c_ulonglong, c_ushort, c_void,
        };
    }
    pub mod unix {
        pub mod ffi {
            pub trait OsStrExt {
                fn from_bytes(slice: &[u8]) -> &Self;
                fn as_bytes(&self) -> &[u8];
            }
            pub trait OsStringExt {
                fn from_vec(vec: crate::vec::Vec<u8>) -> Self;
                fn into_vec(self) -> crate::vec::Vec<u8>;
            }
        }
        // Permissions / Metadata mode bits; the methods are the native
        // types' own (inherent natively, native in the interpreter).
        pub mod fs {
            pub trait PermissionsExt {
                fn mode(&self) -> u32;
                fn set_mode(&mut self, mode: u32);
                fn from_mode(mode: u32) -> Self;
            }
            pub trait MetadataExt {
                fn mode(&self) -> u32;
            }
        }
    }
}

pub mod prelude {
    pub mod v1 {
        pub use crate::borrow::ToOwned;
        pub use crate::boxed::Box;
        pub use crate::clone::Clone;
        pub use crate::cmp::{Eq, Ord, PartialEq, PartialOrd};
        pub use crate::convert::{AsMut, AsRef, From, Into, TryFrom, TryInto};
        pub use crate::default::Default;
        pub use crate::iter::{DoubleEndedIterator, ExactSizeIterator, Extend, FromIterator, IntoIterator, Iterator};
        pub use crate::marker::{Copy, Send, Sized, Sync, Unpin};
        pub use crate::mem::{align_of, align_of_val, drop, size_of, size_of_val};
        pub use crate::ops::{Drop, Fn, FnMut, FnOnce};
        pub use crate::option::Option::{self, None, Some};
        pub use crate::result::Result::{self, Err, Ok};
        pub use crate::string::{String, ToString};
        pub use crate::vec::Vec;
    }
    pub mod rust_2015 { pub use super::v1::*; }
    pub mod rust_2018 { pub use super::v1::*; }
    pub mod rust_2021 { pub use super::v1::*; }
    pub mod rust_2024 { pub use super::v1::*; }
}
