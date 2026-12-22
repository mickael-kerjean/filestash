package adapter

import (
	"context"
	"net/http"

	. "github.com/mickael-kerjean/filestash/server/pkg/core"
	. "github.com/mickael-kerjean/filestash/server/pkg/kernel"

	"github.com/mickael-kerjean/filestash/server/pkg/extension/adapter/runtime"
	"github.com/mickael-kerjean/filestash/server/pkg/utils"
)

func (in *Instance) OnInit() func() {
	return func() {
		if err := in.rt.Call(context.Background(), "on_init", appKey{}, nil); err != nil {
			utils.Log.Error("extension::adapter on_init err=%s", err.Error())
		}
	}
}

func (in *Instance) OnChanges() func() {
	return func() {
		if err := in.rt.Call(context.Background(), "on_changes", appKey{}, nil); err != nil {
			utils.Log.Error("extension::adapter on_changes err=%s", err.Error())
		}
	}
}

func (in *Instance) OnDestroy() func() {
	return func() {
		if err := in.rt.Call(context.Background(), "on_destroy", appKey{}, nil); err != nil {
			utils.Log.Error("extension::adapter on_destroy err=%s", err.Error())
		}
	}
}

type onLogin struct {
	IAuthentication
	rt *runtime.Runtime
}

func (o *onLogin) Callback(formData map[string]string, idpParams map[string]string, res http.ResponseWriter) (map[string]string, error) {
	session, err := o.IAuthentication.Callback(formData, idpParams, res)
	if err != nil {
		return nil, err
	}
	data := &authnData{form: formData, idp: idpParams, session: session}
	if err = o.rt.Call(context.Background(), "on_login", authnKey{}, data); err != nil {
		return nil, err
	}
	return data.session, err
}

func (in *Instance) OnLogin() func() {
	return func() {
		for id, auth := range Hooks.Get.AuthenticationMiddleware() {
			Hooks.Register.AuthenticationMiddleware(id, &onLogin{auth, in.rt})
		}
	}
}
