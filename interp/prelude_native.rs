// Rust definitions of std types the native backend models in Rust (the
// interpreter keeps its own native versions). MIR lowering maps the std
// types by name onto the definitions here (mir/lower_shim.go); nothing in
// this module runs in the interpreter.
pub mod __gorust_std {
    use crate::fmt;

    extern "C" {
        fn gr_sys_clock(clk: i32, out: *mut i64) -> i32;
        fn gr_sys_sleep(secs: u64, nanos: u32);
        fn gr_sys_park_timeout(secs: u64, nanos: u32);
    }

    extern "C" {
        fn gr_co_cx() -> *mut crate::task::Context<'static>;
        fn gr_co_yield();
        fn gr_co_new(entry: fn(*mut u8), arg: *mut u8) -> *mut u8;
        fn gr_co_resume(co: *mut u8, cx: *mut u8) -> i32;
        fn gr_co_free(co: *mut u8);
    }

    // The future of an async fn or block (mir lowerAsyncBody): its body,
    // a closure, runs on a coroutine stack of its own, started by the first
    // poll and resumed by each later one until it returns.
    pub struct Coroutine<F, T> {
        f: Option<F>,
        out: Option<T>,
        co: *mut u8,
    }

    pub fn __gr_async<T, F: FnOnce() -> T>(f: F) -> Coroutine<F, T> {
        Coroutine { f: Some(f), out: None, co: crate::ptr::null_mut() }
    }

    fn __gr_co_entry<T, F: FnOnce() -> T>(p: *mut u8) {
        let this = unsafe { &mut *(p as *mut Coroutine<F, T>) };
        let f = this.f.take().unwrap();
        this.out = Some(f());
    }

    impl<T, F: FnOnce() -> T> crate::future::Future for Coroutine<F, T> {
        type Output = T;
        fn poll(
            self: crate::pin::Pin<&mut Self>,
            cx: &mut crate::task::Context<'_>,
        ) -> crate::task::Poll<T> {
            let this = unsafe { crate::pin::Pin::into_inner_unchecked(self) };
            if this.co.is_null() {
                if this.f.is_none() {
                    panic!("`async fn` resumed after completion");
                }
                let p = this as *mut Coroutine<F, T> as *mut u8;
                this.co = unsafe { gr_co_new(__gr_co_entry::<T, F>, p) };
            }
            let cxp = cx as *mut crate::task::Context<'_> as *mut u8;
            if unsafe { gr_co_resume(this.co, cxp) } == 0 {
                return crate::task::Poll::Pending;
            }
            unsafe { gr_co_free(this.co) };
            this.co = crate::ptr::null_mut();
            crate::task::Poll::Ready(this.out.take().unwrap())
        }
    }

    impl<F, T> Drop for Coroutine<F, T> {
        fn drop(&mut self) {
            unsafe { gr_co_free(self.co) };
        }
    }

    // `x.await` inside an async body (mir lowerAwait): poll x with the
    // Context the body was resumed with; on Pending, yield to the poller
    // (the body's coroutine resumes here on the next poll).
    pub fn __gr_await<F: crate::future::Future>(mut f: F) -> F::Output {
        loop {
            let cx = unsafe { &mut *gr_co_cx() };
            if let crate::task::Poll::Ready(v) = unsafe { crate::pin::Pin::new_unchecked(&mut f) }.poll(cx) {
                return v;
            }
            unsafe { gr_co_yield() };
        }
    }

    const NANOS_PER_SEC: u32 = 1_000_000_000;
    const NANOS_PER_MILLI: u32 = 1_000_000;
    const NANOS_PER_MICRO: u32 = 1_000;
    const MILLIS_PER_SEC: u64 = 1_000;
    const MICROS_PER_SEC: u64 = 1_000_000;

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash, Default)]
    pub struct Duration {
        secs: u64,
        nanos: u32,
    }

    #[derive(Debug, Clone, PartialEq, Eq)]
    pub struct TryFromFloatSecsError {
        negative: bool,
    }
    impl fmt::Display for TryFromFloatSecsError {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            if self.negative {
                f.write_str("cannot convert float seconds to Duration: value is negative")
            } else {
                f.write_str("cannot convert float seconds to Duration: value is either too big or NaN")
            }
        }
    }
    impl crate::error::Error for TryFromFloatSecsError {}

    impl Duration {
        pub const SECOND: Duration = Duration::from_secs(1);
        pub const MILLISECOND: Duration = Duration::from_millis(1);
        pub const MICROSECOND: Duration = Duration::from_micros(1);
        pub const NANOSECOND: Duration = Duration::from_nanos(1);
        pub const ZERO: Duration = Duration::from_nanos(0);
        pub const MAX: Duration = Duration::new(u64::MAX, NANOS_PER_SEC - 1);

        pub const fn new(secs: u64, nanos: u32) -> Duration {
            if nanos < NANOS_PER_SEC {
                Duration { secs, nanos }
            } else {
                let secs = match secs.checked_add((nanos / NANOS_PER_SEC) as u64) {
                    Some(secs) => secs,
                    None => panic!("overflow in Duration::new"),
                };
                let nanos = nanos % NANOS_PER_SEC;
                Duration { secs, nanos }
            }
        }
        pub const fn from_secs(secs: u64) -> Duration {
            Duration { secs, nanos: 0 }
        }
        pub const fn from_millis(millis: u64) -> Duration {
            Duration { secs: millis / MILLIS_PER_SEC, nanos: ((millis % MILLIS_PER_SEC) as u32) * NANOS_PER_MILLI }
        }
        pub const fn from_micros(micros: u64) -> Duration {
            Duration { secs: micros / MICROS_PER_SEC, nanos: ((micros % MICROS_PER_SEC) as u32) * NANOS_PER_MICRO }
        }
        pub const fn from_nanos(nanos: u64) -> Duration {
            Duration { secs: nanos / (NANOS_PER_SEC as u64), nanos: (nanos % (NANOS_PER_SEC as u64)) as u32 }
        }
        pub const fn from_nanos_u128(nanos: u128) -> Duration {
            let secs = nanos / (NANOS_PER_SEC as u128);
            if secs > (u64::MAX as u128) {
                panic!("overflow in Duration::from_nanos_u128");
            }
            Duration { secs: secs as u64, nanos: (nanos % (NANOS_PER_SEC as u128)) as u32 }
        }
        pub const fn from_mins(mins: u64) -> Duration {
            if mins > u64::MAX / 60 {
                panic!("overflow in Duration::from_mins");
            }
            Duration { secs: mins * 60, nanos: 0 }
        }
        pub const fn from_hours(hours: u64) -> Duration {
            if hours > u64::MAX / 3600 {
                panic!("overflow in Duration::from_hours");
            }
            Duration { secs: hours * 3600, nanos: 0 }
        }
        pub const fn is_zero(&self) -> bool {
            self.secs == 0 && self.nanos == 0
        }
        pub const fn as_secs(&self) -> u64 {
            self.secs
        }
        pub const fn subsec_millis(&self) -> u32 {
            self.nanos / NANOS_PER_MILLI
        }
        pub const fn subsec_micros(&self) -> u32 {
            self.nanos / NANOS_PER_MICRO
        }
        pub const fn subsec_nanos(&self) -> u32 {
            self.nanos
        }
        pub const fn as_millis(&self) -> u128 {
            self.secs as u128 * MILLIS_PER_SEC as u128 + (self.nanos / NANOS_PER_MILLI) as u128
        }
        pub const fn as_micros(&self) -> u128 {
            self.secs as u128 * MICROS_PER_SEC as u128 + (self.nanos / NANOS_PER_MICRO) as u128
        }
        pub const fn as_nanos(&self) -> u128 {
            self.secs as u128 * NANOS_PER_SEC as u128 + self.nanos as u128
        }
        pub const fn abs_diff(self, other: Duration) -> Duration {
            if let Some(res) = self.checked_sub(other) {
                res
            } else {
                match other.checked_sub(self) {
                    Some(res) => res,
                    None => Duration::ZERO,
                }
            }
        }
        pub const fn checked_add(self, rhs: Duration) -> Option<Duration> {
            if let Some(mut secs) = self.secs.checked_add(rhs.secs) {
                let mut nanos = self.nanos + rhs.nanos;
                if nanos >= NANOS_PER_SEC {
                    nanos -= NANOS_PER_SEC;
                    if let Some(new_secs) = secs.checked_add(1) {
                        secs = new_secs;
                    } else {
                        return None;
                    }
                }
                Some(Duration { secs, nanos })
            } else {
                None
            }
        }
        pub const fn saturating_add(self, rhs: Duration) -> Duration {
            match self.checked_add(rhs) {
                Some(res) => res,
                None => Duration::MAX,
            }
        }
        pub const fn checked_sub(self, rhs: Duration) -> Option<Duration> {
            if let Some(mut secs) = self.secs.checked_sub(rhs.secs) {
                let nanos = if self.nanos >= rhs.nanos {
                    self.nanos - rhs.nanos
                } else if let Some(sub_secs) = secs.checked_sub(1) {
                    secs = sub_secs;
                    self.nanos + NANOS_PER_SEC - rhs.nanos
                } else {
                    return None;
                };
                Some(Duration { secs, nanos })
            } else {
                None
            }
        }
        pub const fn saturating_sub(self, rhs: Duration) -> Duration {
            match self.checked_sub(rhs) {
                Some(res) => res,
                None => Duration::ZERO,
            }
        }
        pub const fn checked_mul(self, rhs: u32) -> Option<Duration> {
            let total_nanos = self.nanos as u64 * rhs as u64;
            let extra_secs = total_nanos / (NANOS_PER_SEC as u64);
            let nanos = (total_nanos % (NANOS_PER_SEC as u64)) as u32;
            if let Some(s) = self.secs.checked_mul(rhs as u64) {
                if let Some(secs) = s.checked_add(extra_secs) {
                    return Some(Duration { secs, nanos });
                }
            }
            None
        }
        pub const fn saturating_mul(self, rhs: u32) -> Duration {
            match self.checked_mul(rhs) {
                Some(res) => res,
                None => Duration::MAX,
            }
        }
        pub const fn checked_div(self, rhs: u32) -> Option<Duration> {
            if rhs != 0 {
                let (secs, extra_secs) = (self.secs / (rhs as u64), self.secs % (rhs as u64));
                let (mut nanos, extra_nanos) = (self.nanos / rhs, self.nanos % rhs);
                nanos += ((extra_secs * (NANOS_PER_SEC as u64) + extra_nanos as u64) / (rhs as u64)) as u32;
                Some(Duration { secs, nanos })
            } else {
                None
            }
        }
        pub fn as_secs_f64(&self) -> f64 {
            (self.secs as f64) + (self.nanos as f64) / (NANOS_PER_SEC as f64)
        }
        pub fn as_secs_f32(&self) -> f32 {
            (self.secs as f32) + (self.nanos as f32) / (NANOS_PER_SEC as f32)
        }
        pub fn as_millis_f64(&self) -> f64 {
            (self.secs as f64) * (MILLIS_PER_SEC as f64) + (self.nanos as f64) / (NANOS_PER_MILLI as f64)
        }
        pub fn as_millis_f32(&self) -> f32 {
            (self.secs as f32) * (MILLIS_PER_SEC as f32) + (self.nanos as f32) / (NANOS_PER_MILLI as f32)
        }
        pub fn from_secs_f64(secs: f64) -> Duration {
            match Duration::try_from_secs_f64(secs) {
                Ok(v) => v,
                Err(e) => panic!("{}", e),
            }
        }
        pub fn from_secs_f32(secs: f32) -> Duration {
            match Duration::try_from_secs_f32(secs) {
                Ok(v) => v,
                Err(e) => panic!("{}", e),
            }
        }
        pub fn try_from_secs_f32(secs: f32) -> Result<Duration, TryFromFloatSecsError> {
            Duration::try_from_secs_f64(secs as f64)
        }
        pub fn try_from_secs_f64(secs: f64) -> Result<Duration, TryFromFloatSecsError> {
            if secs < 0.0 {
                return Err(TryFromFloatSecsError { negative: true });
            }
            let bits = secs.to_bits();
            let mant: u64 = (bits & ((1u64 << 52) - 1)) | (1u64 << 52);
            let exp: i16 = ((bits >> 52) & 0x7ff) as i16 - 1023;
            let (s, n): (u64, u32) = if exp < -31 {
                (0u64, 0u32)
            } else if exp < 0 {
                let t: u128 = (mant as u128) << ((44 + exp as i32) as u32);
                let nanos_offset: u32 = 52 + 44;
                let nanos_tmp: u128 = (NANOS_PER_SEC as u128) * t;
                let nanos = (nanos_tmp >> nanos_offset) as u32;
                let rem_mask: u128 = (1u128 << nanos_offset) - 1;
                let rem_msb_mask: u128 = 1u128 << (nanos_offset - 1);
                let rem = nanos_tmp & rem_mask;
                let is_tie = rem == rem_msb_mask;
                let is_even = (nanos & 1) == 0;
                let rem_msb = nanos_tmp & rem_msb_mask == 0;
                let add_ns = !(rem_msb || (is_even && is_tie));
                let nanos = nanos + add_ns as u32;
                if nanos != NANOS_PER_SEC { (0, nanos) } else { (1, 0) }
            } else if exp < 52 {
                let s = mant >> (52 - exp as u32);
                let t: u128 = ((mant << (exp as u32)) & ((1u64 << 52) - 1)) as u128;
                let nanos_offset: u32 = 52;
                let nanos_tmp: u128 = (NANOS_PER_SEC as u128) * t;
                let nanos = (nanos_tmp >> nanos_offset) as u32;
                let rem_mask: u128 = (1u128 << nanos_offset) - 1;
                let rem_msb_mask: u128 = 1u128 << (nanos_offset - 1);
                let rem = nanos_tmp & rem_mask;
                let is_tie = rem == rem_msb_mask;
                let is_even = (nanos & 1) == 0;
                let rem_msb = nanos_tmp & rem_msb_mask == 0;
                let add_ns = !(rem_msb || (is_even && is_tie));
                let nanos = nanos + add_ns as u32;
                if nanos != NANOS_PER_SEC { (s, nanos) } else { (s + 1, 0) }
            } else if exp < 64 {
                (mant << ((exp - 52) as u32), 0)
            } else {
                return Err(TryFromFloatSecsError { negative: false });
            };
            Ok(Duration::new(s, n))
        }
        pub fn mul_f64(self, rhs: f64) -> Duration {
            Duration::from_secs_f64(rhs * self.as_secs_f64())
        }
        pub fn mul_f32(self, rhs: f32) -> Duration {
            Duration::from_secs_f32(rhs * self.as_secs_f32())
        }
        pub fn div_f64(self, rhs: f64) -> Duration {
            Duration::from_secs_f64(self.as_secs_f64() / rhs)
        }
        pub fn div_f32(self, rhs: f32) -> Duration {
            Duration::from_secs_f32(self.as_secs_f32() / rhs)
        }
        pub fn div_duration_f64(self, rhs: Duration) -> f64 {
            let self_nanos = (self.secs as f64) * (NANOS_PER_SEC as f64) + (self.nanos as f64);
            let rhs_nanos = (rhs.secs as f64) * (NANOS_PER_SEC as f64) + (rhs.nanos as f64);
            self_nanos / rhs_nanos
        }
        pub fn div_duration_f32(self, rhs: Duration) -> f32 {
            let self_nanos = (self.secs as f32) * (NANOS_PER_SEC as f32) + (self.nanos as f32);
            let rhs_nanos = (rhs.secs as f32) * (NANOS_PER_SEC as f32) + (rhs.nanos as f32);
            self_nanos / rhs_nanos
        }
    }

    impl crate::ops::Add for Duration {
        type Output = Duration;
        fn add(self, rhs: Duration) -> Duration {
            self.checked_add(rhs).expect("overflow when adding durations")
        }
    }
    impl crate::ops::AddAssign for Duration {
        fn add_assign(&mut self, rhs: Duration) {
            *self = *self + rhs;
        }
    }
    impl crate::ops::Sub for Duration {
        type Output = Duration;
        fn sub(self, rhs: Duration) -> Duration {
            self.checked_sub(rhs).expect("overflow when subtracting durations")
        }
    }
    impl crate::ops::SubAssign for Duration {
        fn sub_assign(&mut self, rhs: Duration) {
            *self = *self - rhs;
        }
    }
    impl crate::ops::Mul<u32> for Duration {
        type Output = Duration;
        fn mul(self, rhs: u32) -> Duration {
            self.checked_mul(rhs).expect("overflow when multiplying duration by scalar")
        }
    }
    impl crate::ops::Mul<Duration> for u32 {
        type Output = Duration;
        fn mul(self, rhs: Duration) -> Duration {
            rhs.checked_mul(self).expect("overflow when multiplying scalar by duration")
        }
    }
    impl crate::ops::MulAssign<u32> for Duration {
        fn mul_assign(&mut self, rhs: u32) {
            *self = *self * rhs;
        }
    }
    impl crate::ops::Div<u32> for Duration {
        type Output = Duration;
        fn div(self, rhs: u32) -> Duration {
            self.checked_div(rhs).expect("divide by zero error when dividing duration by scalar")
        }
    }
    impl crate::ops::DivAssign<u32> for Duration {
        fn div_assign(&mut self, rhs: u32) {
            *self = *self / rhs;
        }
    }
    impl crate::iter::Sum<Duration> for Duration {
        fn sum<I: Iterator<Item = Duration>>(iter: I) -> Duration {
            let mut total = Duration::ZERO;
            for d in iter {
                total = total.checked_add(d).expect("overflow in iter::sum over durations");
            }
            total
        }
    }
    impl<'a> crate::iter::Sum<&'a Duration> for Duration {
        fn sum<I: Iterator<Item = &'a Duration>>(iter: I) -> Duration {
            let mut total = Duration::ZERO;
            for d in iter {
                total = total.checked_add(*d).expect("overflow in iter::sum over durations");
            }
            total
        }
    }

    impl fmt::Debug for Duration {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            let prefix = if f.sign_plus() { "+" } else { "" };
            if self.secs > 0 {
                fmt_decimal(f, self.secs, self.nanos, NANOS_PER_SEC / 10, prefix, "s")
            } else if self.nanos >= NANOS_PER_MILLI {
                fmt_decimal(f, (self.nanos / NANOS_PER_MILLI) as u64, self.nanos % NANOS_PER_MILLI, NANOS_PER_MILLI / 10, prefix, "ms")
            } else if self.nanos >= NANOS_PER_MICRO {
                fmt_decimal(f, (self.nanos / NANOS_PER_MICRO) as u64, self.nanos % NANOS_PER_MICRO, NANOS_PER_MICRO / 10, prefix, "\u{b5}s")
            } else {
                fmt_decimal(f, self.nanos as u64, 0, 1, prefix, "ns")
            }
        }
    }

    // core::time's fmt_decimal: the integer part, then up to 9 fractional
    // digits (rounded to the requested precision), then the unit.
    fn fmt_decimal(
        f: &mut fmt::Formatter<'_>,
        integer_part: u64,
        mut fractional_part: u32,
        mut divisor: u32,
        prefix: &str,
        postfix: &str,
    ) -> fmt::Result {
        let mut buf = [b'0'; 9];
        let mut pos = 0usize;
        let prec = f.precision();
        let maxd = match prec {
            Some(p) => if p < 9 { p } else { 9 },
            None => 9,
        };
        while fractional_part > 0 && pos < maxd {
            buf[pos] = b'0' + (fractional_part / divisor) as u8;
            fractional_part %= divisor;
            divisor /= 10;
            pos += 1;
        }
        let integer_part: Option<u64> = if fractional_part > 0 && fractional_part >= divisor * 5 {
            let mut rev_pos = pos;
            let mut carry = true;
            while carry && rev_pos > 0 {
                rev_pos -= 1;
                if buf[rev_pos] < b'9' {
                    buf[rev_pos] += 1;
                    carry = false;
                } else {
                    buf[rev_pos] = b'0';
                }
            }
            if carry { integer_part.checked_add(1) } else { Some(integer_part) }
        } else {
            Some(integer_part)
        };
        let end = match prec {
            Some(p) => if p < 9 { p } else { 9 },
            None => pos,
        };
        let mut out = crate::string::String::new();
        out.push_str(prefix);
        match integer_part {
            Some(ip) => out.push_str(&ip.to_string()),
            None => out.push_str("18446744073709551616"),
        }
        if end > 0 {
            out.push('.');
            let mut i = 0usize;
            while i < end {
                out.push(buf[i] as char);
                i += 1;
            }
            let w = match prec {
                Some(p) => p,
                None => pos,
            };
            while i < w {
                out.push('0');
                i += 1;
            }
        }
        out.push_str(postfix);
        match f.width() {
            None => f.write_str(&out),
            Some(requested_w) => {
                let actual_w = out.chars().count();
                if requested_w <= actual_w {
                    f.write_str(&out)
                } else {
                    let pad = requested_w - actual_w;
                    let fill = f.fill();
                    let (pre, post) = match f.align() {
                        Some(fmt::Alignment::Right) => (pad, 0),
                        Some(fmt::Alignment::Center) => (pad / 2, (pad + 1) / 2),
                        _ => (0, pad),
                    };
                    let mut k = 0usize;
                    while k < pre {
                        f.write_char(fill)?;
                        k += 1;
                    }
                    f.write_str(&out)?;
                    k = 0;
                    while k < post {
                        f.write_char(fill)?;
                        k += 1;
                    }
                    Ok(())
                }
            }
        }
    }

    pub fn thread_sleep(d: Duration) {
        unsafe { gr_sys_sleep(d.secs, d.nanos) }
    }

    pub fn thread_park_timeout(d: Duration) {
        unsafe { gr_sys_park_timeout(d.secs, d.nanos) }
    }

    fn clock(clk: i32) -> Duration {
        let mut ts = [0i64; 2];
        unsafe {
            gr_sys_clock(clk, ts.as_mut_ptr());
        }
        Duration::new(ts[0] as u64, ts[1] as u32)
    }

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
    pub struct Instant {
        t: Duration,
    }

    impl Instant {
        pub fn now() -> Instant {
            Instant { t: clock(1) }
        }
        pub fn duration_since(&self, earlier: Instant) -> Duration {
            self.t.saturating_sub(earlier.t)
        }
        pub fn checked_duration_since(&self, earlier: Instant) -> Option<Duration> {
            self.t.checked_sub(earlier.t)
        }
        pub fn saturating_duration_since(&self, earlier: Instant) -> Duration {
            self.t.saturating_sub(earlier.t)
        }
        pub fn elapsed(&self) -> Duration {
            Instant::now().duration_since(*self)
        }
        pub fn checked_add(&self, duration: Duration) -> Option<Instant> {
            match self.t.checked_add(duration) {
                Some(t) => Some(Instant { t }),
                None => None,
            }
        }
        pub fn checked_sub(&self, duration: Duration) -> Option<Instant> {
            match self.t.checked_sub(duration) {
                Some(t) => Some(Instant { t }),
                None => None,
            }
        }
    }
    impl crate::ops::Add<Duration> for Instant {
        type Output = Instant;
        fn add(self, other: Duration) -> Instant {
            self.checked_add(other).expect("overflow when adding duration to instant")
        }
    }
    impl crate::ops::AddAssign<Duration> for Instant {
        fn add_assign(&mut self, other: Duration) {
            *self = *self + other;
        }
    }
    impl crate::ops::Sub<Duration> for Instant {
        type Output = Instant;
        fn sub(self, other: Duration) -> Instant {
            self.checked_sub(other).expect("overflow when subtracting duration from instant")
        }
    }
    impl crate::ops::SubAssign<Duration> for Instant {
        fn sub_assign(&mut self, other: Duration) {
            *self = *self - other;
        }
    }
    impl crate::ops::Sub<Instant> for Instant {
        type Output = Duration;
        fn sub(self, other: Instant) -> Duration {
            self.duration_since(other)
        }
    }
    impl fmt::Debug for Instant {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("Instant").field("tv_sec", &self.t.secs).field("tv_nsec", &self.t.nanos).finish()
        }
    }

    #[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Hash)]
    pub struct SystemTime {
        t: Duration,
    }

    #[derive(Clone, Debug)]
    pub struct SystemTimeError(Duration);
    impl SystemTimeError {
        pub fn duration(&self) -> Duration {
            self.0
        }
    }
    impl fmt::Display for SystemTimeError {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.write_str("second time provided was later than self")
        }
    }
    impl crate::error::Error for SystemTimeError {}

    impl SystemTime {
        pub const UNIX_EPOCH: SystemTime = SystemTime { t: Duration::ZERO };
        pub fn now() -> SystemTime {
            SystemTime { t: clock(0) }
        }
        pub fn duration_since(&self, earlier: SystemTime) -> Result<Duration, SystemTimeError> {
            match self.t.checked_sub(earlier.t) {
                Some(d) => Ok(d),
                None => Err(SystemTimeError(earlier.t - self.t)),
            }
        }
        pub fn elapsed(&self) -> Result<Duration, SystemTimeError> {
            SystemTime::now().duration_since(*self)
        }
        pub fn checked_add(&self, duration: Duration) -> Option<SystemTime> {
            match self.t.checked_add(duration) {
                Some(t) => Some(SystemTime { t }),
                None => None,
            }
        }
        pub fn checked_sub(&self, duration: Duration) -> Option<SystemTime> {
            match self.t.checked_sub(duration) {
                Some(t) => Some(SystemTime { t }),
                None => None,
            }
        }
    }
    impl crate::ops::Add<Duration> for SystemTime {
        type Output = SystemTime;
        fn add(self, dur: Duration) -> SystemTime {
            self.checked_add(dur).expect("overflow when adding duration to instant")
        }
    }
    impl crate::ops::AddAssign<Duration> for SystemTime {
        fn add_assign(&mut self, other: Duration) {
            *self = *self + other;
        }
    }
    impl crate::ops::Sub<Duration> for SystemTime {
        type Output = SystemTime;
        fn sub(self, dur: Duration) -> SystemTime {
            self.checked_sub(dur).expect("overflow when subtracting duration from instant")
        }
    }
    impl crate::ops::SubAssign<Duration> for SystemTime {
        fn sub_assign(&mut self, other: Duration) {
            *self = *self - other;
        }
    }
    impl fmt::Debug for SystemTime {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("SystemTime").field("tv_sec", &(self.t.secs as i64)).field("tv_nsec", &self.t.nanos).finish()
        }
    }

    // ---- std::sync::mpsc for the native backend: a Mutex-guarded queue with
    // a Condvar; senders are counted, the receiver's liveness is a flag.
    use crate::sync::mpsc::{RecvError, RecvTimeoutError, SendError, TryRecvError, TrySendError};

    pub struct MpscInner<T> {
        q: crate::collections::VecDeque<T>,
        senders: usize,
        alive: bool,
        // usize::MAX for an unbounded channel; 0 is a rendezvous channel.
        cap: usize,
    }
    pub struct MpscShared<T> {
        m: crate::sync::Mutex<MpscInner<T>>,
        cv: crate::sync::Condvar,
    }
    pub struct MpscSender<T> {
        s: crate::sync::Arc<MpscShared<T>>,
    }
    pub struct MpscSyncSender<T> {
        s: crate::sync::Arc<MpscShared<T>>,
    }
    pub struct MpscReceiver<T> {
        s: crate::sync::Arc<MpscShared<T>>,
    }

    fn mpsc_new<T>(cap: usize) -> crate::sync::Arc<MpscShared<T>> {
        crate::sync::Arc::new(MpscShared {
            m: crate::sync::Mutex::new(MpscInner { q: crate::collections::VecDeque::new(), senders: 1, alive: true, cap }),
            cv: crate::sync::Condvar::new(),
        })
    }
    pub fn mpsc_channel<T>() -> (MpscSender<T>, MpscReceiver<T>) {
        let s = mpsc_new(usize::MAX);
        (MpscSender { s: s.clone() }, MpscReceiver { s })
    }
    pub fn mpsc_sync_channel<T>(bound: usize) -> (MpscSyncSender<T>, MpscReceiver<T>) {
        let s = mpsc_new(bound);
        (MpscSyncSender { s: s.clone() }, MpscReceiver { s })
    }

    fn mpsc_send<T>(s: &MpscShared<T>, t: T) -> Result<(), SendError<T>> {
        let mut g = s.m.lock().unwrap();
        let room = if g.cap == 0 { 1 } else { g.cap };
        while g.alive && g.q.len() >= room {
            g = s.cv.wait(g).unwrap();
        }
        if !g.alive {
            return Err(SendError(t));
        }
        g.q.push_back(t);
        s.cv.notify_all();
        if g.cap == 0 {
            while g.alive && !g.q.is_empty() {
                g = s.cv.wait(g).unwrap();
            }
        }
        Ok(())
    }
    fn mpsc_drop_sender<T>(s: &MpscShared<T>) {
        let mut g = s.m.lock().unwrap();
        g.senders -= 1;
        s.cv.notify_all();
    }
    fn mpsc_clone_sender<T>(s: &crate::sync::Arc<MpscShared<T>>) -> crate::sync::Arc<MpscShared<T>> {
        s.m.lock().unwrap().senders += 1;
        s.clone()
    }

    impl<T> MpscSender<T> {
        pub fn send(&self, t: T) -> Result<(), SendError<T>> {
            mpsc_send(&self.s, t)
        }
    }
    impl<T> Clone for MpscSender<T> {
        fn clone(&self) -> MpscSender<T> {
            MpscSender { s: mpsc_clone_sender(&self.s) }
        }
    }
    impl<T> Drop for MpscSender<T> {
        fn drop(&mut self) {
            mpsc_drop_sender(&self.s);
        }
    }
    impl<T> fmt::Debug for MpscSender<T> {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("Sender").finish_non_exhaustive()
        }
    }

    impl<T> MpscSyncSender<T> {
        pub fn send(&self, t: T) -> Result<(), SendError<T>> {
            mpsc_send(&self.s, t)
        }
        pub fn try_send(&self, t: T) -> Result<(), TrySendError<T>> {
            let mut g = self.s.m.lock().unwrap();
            if !g.alive {
                return Err(TrySendError::Disconnected(t));
            }
            if g.q.len() >= g.cap {
                return Err(TrySendError::Full(t));
            }
            g.q.push_back(t);
            self.s.cv.notify_all();
            Ok(())
        }
    }
    impl<T> Clone for MpscSyncSender<T> {
        fn clone(&self) -> MpscSyncSender<T> {
            MpscSyncSender { s: mpsc_clone_sender(&self.s) }
        }
    }
    impl<T> Drop for MpscSyncSender<T> {
        fn drop(&mut self) {
            mpsc_drop_sender(&self.s);
        }
    }
    impl<T> fmt::Debug for MpscSyncSender<T> {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("SyncSender").finish_non_exhaustive()
        }
    }

    impl<T> MpscReceiver<T> {
        pub fn recv(&self) -> Result<T, RecvError> {
            let mut g = self.s.m.lock().unwrap();
            loop {
                if let Some(t) = g.q.pop_front() {
                    self.s.cv.notify_all();
                    return Ok(t);
                }
                if g.senders == 0 {
                    return Err(RecvError);
                }
                g = self.s.cv.wait(g).unwrap();
            }
        }
        pub fn try_recv(&self) -> Result<T, TryRecvError> {
            let mut g = self.s.m.lock().unwrap();
            if let Some(t) = g.q.pop_front() {
                self.s.cv.notify_all();
                return Ok(t);
            }
            if g.senders == 0 {
                Err(TryRecvError::Disconnected)
            } else {
                Err(TryRecvError::Empty)
            }
        }
        pub fn recv_timeout(&self, timeout: Duration) -> Result<T, RecvTimeoutError> {
            let start = Instant::now();
            let mut g = self.s.m.lock().unwrap();
            loop {
                if let Some(t) = g.q.pop_front() {
                    self.s.cv.notify_all();
                    return Ok(t);
                }
                if g.senders == 0 {
                    return Err(RecvTimeoutError::Disconnected);
                }
                let spent = start.elapsed();
                if spent >= timeout {
                    return Err(RecvTimeoutError::Timeout);
                }
                g = self.s.cv.wait_timeout(g, timeout - spent).unwrap().0;
            }
        }
        pub fn iter(&self) -> MpscIter<'_, T> {
            MpscIter { rx: self }
        }
        pub fn try_iter(&self) -> MpscTryIter<'_, T> {
            MpscTryIter { rx: self }
        }
    }
    impl<T> Drop for MpscReceiver<T> {
        fn drop(&mut self) {
            let mut g = self.s.m.lock().unwrap();
            g.alive = false;
            self.s.cv.notify_all();
        }
    }
    impl<T> fmt::Debug for MpscReceiver<T> {
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            f.debug_struct("Receiver").finish_non_exhaustive()
        }
    }

    pub struct MpscIter<'a, T> {
        rx: &'a MpscReceiver<T>,
    }
    impl<'a, T> Iterator for MpscIter<'a, T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.rx.recv().ok()
        }
    }
    pub struct MpscTryIter<'a, T> {
        rx: &'a MpscReceiver<T>,
    }
    impl<'a, T> Iterator for MpscTryIter<'a, T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.rx.try_recv().ok()
        }
    }
    pub struct MpscIntoIter<T> {
        rx: MpscReceiver<T>,
    }
    impl<T> Iterator for MpscIntoIter<T> {
        type Item = T;
        fn next(&mut self) -> Option<T> {
            self.rx.recv().ok()
        }
    }
    impl<T> IntoIterator for MpscReceiver<T> {
        type Item = T;
        type IntoIter = MpscIntoIter<T>;
        fn into_iter(self) -> MpscIntoIter<T> {
            MpscIntoIter { rx: self }
        }
    }
    impl<'a, T> IntoIterator for &'a MpscReceiver<T> {
        type Item = T;
        type IntoIter = MpscIter<'a, T>;
        fn into_iter(self) -> MpscIter<'a, T> {
            self.iter()
        }
    }

    // ---- std::process::ExitCode and main's Termination -------------------
    #[derive(Clone, Copy, PartialEq, Eq)]
    pub struct ExitCode(u8);

    impl ExitCode {
        pub const SUCCESS: ExitCode = ExitCode(0);
        pub const FAILURE: ExitCode = ExitCode(1);
    }

    impl crate::convert::From<u8> for ExitCode {
        fn from(code: u8) -> ExitCode {
            ExitCode(code)
        }
    }

    impl fmt::Debug for ExitCode {
        // std on Unix: `ExitCode(unix_exit_status(N))`.
        fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
            write!(f, "ExitCode(unix_exit_status({}))", self.0)
        }
    }

    // Run main and return the exit status its result reports
    // (std::process::Termination for ExitCode, Result<(), E> and
    // Result<ExitCode, E>); a `()` main keeps the plain C entry.
    pub fn gr_run_main_exit(main: fn() -> ExitCode) -> i32 {
        main().0 as i32
    }
    fn gr_report_err<E: fmt::Debug>(e: E) -> i32 {
        eprintln!("Error: {:?}", e);
        1
    }
    pub fn gr_run_main_result_unit<E: fmt::Debug>(main: fn() -> Result<(), E>) -> i32 {
        match main() {
            Ok(()) => 0,
            Err(e) => gr_report_err(e),
        }
    }
    pub fn gr_run_main_result_exit<E: fmt::Debug>(main: fn() -> Result<ExitCode, E>) -> i32 {
        match main() {
            Ok(c) => c.0 as i32,
            Err(e) => gr_report_err(e),
        }
    }
}
