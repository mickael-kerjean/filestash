use std::collections::HashMap;

pub trait Lifecycle {
    fn on_init(&self) {}

    fn on_changes(&self) {}

    fn on_destroy(&self) {}

    fn on_login(&self, _form: &HashMap<String, String>, _idp: &HashMap<String, String>, _session: &mut HashMap<String, String>) {}
}

pub trait OnInit {
    fn on_init(&self);
}

impl<T: Lifecycle> OnInit for T {
    fn on_init(&self) {
        Lifecycle::on_init(self)
    }
}

pub trait OnChanges {
    fn on_changes(&self);
}

impl<T: Lifecycle> OnChanges for T {
    fn on_changes(&self) {
        Lifecycle::on_changes(self)
    }
}

pub trait OnDestroy {
    fn on_destroy(&self);
}

impl<T: Lifecycle> OnDestroy for T {
    fn on_destroy(&self) {
        Lifecycle::on_destroy(self)
    }
}

pub trait OnLogin {
    fn on_login(&self, _form: &HashMap<String, String>, _idp: &HashMap<String, String>, _session: &mut HashMap<String, String>);
}

impl<T: Lifecycle> OnLogin for T {
    fn on_login(&self, form: &HashMap<String, String>, idp: &HashMap<String, String>, session: &mut HashMap<String, String>) {
        Lifecycle::on_login(self, form, idp, session)
    }
}
