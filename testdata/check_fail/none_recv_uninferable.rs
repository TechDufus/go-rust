// E0282: a method on an untyped `None` whose result never mentions the
// Option's T: `None.is_some()` / `None.is_none()` and `None.and(o)`, even
// when the binding is annotated. Methods that take T from an argument or a
// closure stay accepted, as does a typed or turbofished None and a user
// enum's own `None` variant.
mod user {
    pub enum Maybe {
        None,
        Some(u8),
    }
    impl Maybe {
        pub fn is_some(&self) -> bool {
            matches!(self, Maybe::Some(_))
        }
    }
}

fn rejected_is_some() {
    let _a = None.is_some();
}
fn rejected_is_none() {
    let _b = None.is_none();
}
fn rejected_and() {
    let _c = None.and(Some(1u8));
}
fn rejected_and_annotated() {
    let _d: Option<u8> = None.and(Some(1u8));
}
fn rejected_paren() {
    let _e = (None).is_some();
}

fn accepted() {
    let _a = None.unwrap_or(5u8);
    let _b = None.or(Some(5u8));
    let _c = None.xor(Some(5u8));
    let _d = None.map(|x: u8| x);
    let _e = None::<u8>.is_some();
    let _f = None::<u8>.and(Some(1u8));
    let _g = Option::<u8>::None.is_none();
    let o: Option<u8> = None;
    let _h = o.and(Some(2u8)).is_some();
    {
        use user::Maybe::*;
        let _i = None.is_some();
        let _ = Some(1);
    }
}

fn main() {
    rejected_is_some();
    rejected_is_none();
    rejected_and();
    rejected_and_annotated();
    rejected_paren();
    accepted();
}
