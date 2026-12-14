// `write!` into a String needs fmt::Write in scope. `use std::fmt::Write as
// _;` brings it in without a name (clap's output modules), also for the
// module's fns and impls; a module without the import is still an error.

mod usage {
    use std::fmt::Write as _;

    pub struct Usage<'a> {
        pub name: &'a str,
    }

    impl Usage<'_> {
        pub fn write(&self, out: &mut String) {
            let _ = write!(out, "--{}", self.name);
        }
    }

    pub fn plain() -> String {
        let mut s = String::new();
        let _ = writeln!(s, "x{}", 1);
        s
    }
}

mod no_import {
    pub fn broken() -> String {
        let mut s = String::new();
        let _ = write!(s, "y");
        s
    }
}

fn main() {
    let mut out = String::new();
    usage::Usage { name: "n" }.write(&mut out);
    println!("{out}{}{}", usage::plain(), no_import::broken());
}
