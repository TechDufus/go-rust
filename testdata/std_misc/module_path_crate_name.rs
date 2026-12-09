// module_path!() starts with the crate's name (the file stem for a single
// file, cargo's target name for a package), never a fixed `main`; log's
// default record target is this path.
mod inner {
    pub mod deep {
        pub fn p() -> &'static str {
            module_path!()
        }
    }
    pub fn here() -> &'static str {
        module_path!()
    }
}

fn main() {
    println!("{}", module_path!());
    println!("{}", inner::here());
    println!("{}", inner::deep::p());
    println!("{}", module_path!().starts_with("module_path_crate_name"));
}
