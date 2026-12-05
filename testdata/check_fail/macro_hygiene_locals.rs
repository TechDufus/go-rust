//~ E0425
macro_rules! f {
    () => {
        n
    };
}
macro_rules! g {
    ($e:expr) => {{
        let n = 1;
        $e + n
    }};
}
macro_rules! def {
    ($i:ident) => {
        let $i = 5;
    };
}
fn main() {
    let n = 3;
    let _ = f!();
    let _ = g!(n);
    def!(z);
    let _ = z;
    // fine: a macro defined in the body sees the locals before it
    let m = 7;
    macro_rules! local_m {
        () => {
            m
        };
    }
    let _ = local_m!();
    nested!();
}
// fine: a macro defined by another macro's expansion inside a body
macro_rules! nested {
    () => {
        let x = 1;
        macro_rules! inner {
            () => {
                x
            };
        }
        let _ = inner!();
    };
}
