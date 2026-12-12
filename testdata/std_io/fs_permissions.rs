// fs::Metadata::permissions, Permissions::readonly / set_readonly / mode
// (unix PermissionsExt) and fs::set_permissions.
use std::fs;
use std::os::unix::fs::PermissionsExt;

fn main() {
    let dir = std::env::temp_dir().join("gorust_perm_probe");
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir(&dir).unwrap();
    let m = fs::metadata(&dir).unwrap();
    println!("{} {}", m.is_dir(), m.permissions().readonly());
    let f = dir.join("f.txt");
    fs::write(&f, "x").unwrap();
    let mut p = fs::metadata(&f).unwrap().permissions();
    println!("{:o}", p.mode() & 0o700);
    p.set_readonly(true);
    fs::set_permissions(&f, p).unwrap();
    let q = fs::metadata(&f).unwrap().permissions();
    println!("{} {:o}", q.readonly(), q.mode() & 0o222);
    fs::remove_dir_all(&dir).unwrap();
}
