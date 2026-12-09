package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/knadh/listmonk/internal/auth"
	"github.com/knadh/listmonk/internal/bounce"
	"github.com/knadh/listmonk/models"
	"github.com/labstack/echo/v5"
)

// bouncesQueryDefaults is the allowlist of filter query params.
var bouncesQueryDefaults = map[string]string{
	"page":        "",
	"per_page":    "",
	"order_by":    "",
	"order":       "",
	"source":      "",
	"type":        "",
	"campaign_id": "",
}

// bouncesView is the admin page view for the bounces list page.
type bouncesView struct {
	adminView

	Bounces []models.Bounce
	Page    models.PageProps
}

// ViewBounces renders the HTML view for bounces.
func (a *App) ViewBounces(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)

	q := makeQuery(c.Request().URL.Query(), bouncesQueryDefaults)

	campID, _ := strconv.Atoi(q.Get("campaign_id"))

	// Query and fetch bounces from the DB.
	pg := a.pg.NewFromURL(q)
	res, total, err := a.core.QueryBounces(campID, 0, q.Get("source"), q.Get("type"), q.Get("order_by"), q.Get("order"), pg.Offset, pg.Limit, allLists, listIDs)
	if err != nil {
		return err
	}

	data := bouncesView{
		adminView: newAdminView(c, a.i18n.T("globals.terms.bounces"), "", "subscribers.bounces"),
		Bounces:   res,
		Page:      models.NewPageProps(q, total, pg.Page, pg.PerPage),
	}

	return renderPaginated(c, "admin-bounces", data, data.Page, len(res))
}

// GetBounce handles retrieval of a specific bounce record by ID.
func (a *App) GetBounce(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)

	// Fetch one bounce from the DB.
	id := getID(c)
	out, err := a.core.GetBounce(id, allLists, listIDs)
	if err != nil {
		return err
	}

	return c.JSON(http.StatusOK, okResp{out})
}

// GetBounces handles retrieval of bounce records.
func (a *App) GetBounces(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)

	var (
		campID, _ = strconv.Atoi(c.QueryParam("campaign_id"))
		source    = c.FormValue("source")
		typ       = c.FormValue("type")
		orderBy   = c.FormValue("order_by")
		order     = c.FormValue("order")

		pg = a.pg.NewFromURL(c.Request().URL.Query())
	)

	// Query and fetch bounces from the DB.
	res, total, err := a.core.QueryBounces(campID, 0, source, typ, orderBy, order, pg.Offset, pg.Limit, allLists, listIDs)
	if err != nil {
		return err
	}

	// No results.
	if len(res) == 0 {
		return c.JSON(http.StatusOK, okResp{models.PageResults{Results: []models.Bounce{}}})
	}

	out := models.PageResults{
		Results: res,
		PageProps: models.PageProps{
			Total:   total,
			Page:    pg.Page,
			PerPage: pg.PerPage,
		},
	}

	return c.JSON(http.StatusOK, okResp{out})
}

// GetSubscriberBounces retrieves a subscriber's bounce records.
func (a *App) GetSubscriberBounces(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeGet | auth.PermTypeManage)

	subID := getID(c)

	// Verify list permissions.
	if err := a.hasSubPerm(user, auth.PermTypeGet|auth.PermTypeManage, []int{subID}, false); err != nil {
		return err
	}

	// Query and fetch bounces from the DB.
	out, _, err := a.core.QueryBounces(0, subID, "", "", "", "", 0, 1000, allLists, listIDs)
	if err != nil {
		return err
	}

	return c.JSON(http.StatusOK, okResp{out})
}

// DeleteBounces handles bounce deletion of a list.
func (a *App) DeleteBounces(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeManage)

	all, _ := strconv.ParseBool(c.QueryParam("all"))

	var ids []int
	if !all || len(c.QueryParams()["id"]) > 0 {
		// There are multiple IDs in the query string.
		res, err := parseStringIDs(c.Request().URL.Query()["id"])
		if err != nil {
			return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidID", "error", err.Error()))
		}
		if len(res) == 0 {
			return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidID"))
		}

		ids = res
		all = false
	}

	campID, err := strconv.Atoi(c.QueryParam("campaign_id"))
	if c.QueryParam("campaign_id") != "" && (err != nil || campID < 1) {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("globals.messages.invalidID"))
	}

	// Delete bounces from the DB.
	if err := a.core.DeleteBounces(ids, all, campID, c.QueryParam("source"), c.QueryParam("type"), allLists, listIDs); err != nil {
		return err
	}

	return c.JSON(http.StatusOK, okResp{true})
}

// DeleteBounce handles bounce deletion of a single bounce record.
func (a *App) DeleteBounce(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeManage)

	// Delete bounces from the DB.
	id := getID(c)
	if err := a.core.DeleteBounces([]int{id}, false, 0, "", "", allLists, listIDs); err != nil {
		return err
	}

	return c.JSON(http.StatusOK, okResp{true})
}

// BlocklistBouncedSubscribers blocklists subscribers matching bounce IDs or filters.
func (a *App) BlocklistBouncedSubscribers(c *echo.Context) error {
	user := auth.GetUser(c)

	// Get the permitted lists for the user to filter bounces by.
	allLists, listIDs := user.GetPermittedLists(auth.PermTypeManage)

	ids, err := parseStringIDs(c.QueryParams()["id"])
	if err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("globals.messages.invalidID"))
	}

	campID, err := strconv.Atoi(c.QueryParam("campaign_id"))
	if c.QueryParam("campaign_id") != "" && (err != nil || campID < 1) {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("globals.messages.invalidID"))
	}

	if err := a.core.BlocklistBouncedSubscribers(ids, campID, c.QueryParam("source"), c.QueryParam("type"), allLists, listIDs); err != nil {
		return err
	}

	return c.JSON(http.StatusOK, okResp{true})
}

// BounceWebhook records a bounce posted to the authenticated bounce API.
func (a *App) BounceWebhook(c *echo.Context) error {
	// If bounce processing is disabled, a.bounce will be nil.
	// Return early to prevent nil pointer dereference.
	if a.bounce == nil {
		return echo.NewHTTPError(http.StatusServiceUnavailable,
			a.i18n.Ts("globals.messages.internalError"))
	}

	rawReq, err := readBounceBody(c)
	if err != nil {
		return err
	}

	var b models.Bounce
	if err := json.Unmarshal(rawReq, &b); err != nil {
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidData")+":"+err.Error())
	}

	if bv, err := a.validateBounceFields(b); err != nil {
		return err
	} else {
		b = bv
	}

	if len(b.Meta) == 0 {
		b.Meta = json.RawMessage("{}")
	}

	if b.CreatedAt.Year() == 0 {
		b.CreatedAt = time.Now()
	}

	// Bounces posted to the API are not tied to a channel.
	b.Channel = bounceChannelAPI

	if err := a.bounce.Record(b); err != nil {
		a.log.Printf("error recording bounce: %v", err)
	}

	return c.JSON(http.StatusOK, okResp{true})
}

// bounceChannelAPI is the channel recorded for bounces posted to the bounce API.
const bounceChannelAPI = "API"

// ChannelBounceWebhook takes a bounce notification from the provider of an SMTP
// server or messenger, at the channel's own URL.
func (a *App) ChannelBounceWebhook(c *echo.Context) error {
	var h *bounce.Hook
	if a.bounce != nil {
		h = a.bounce.Hook(c.Param("uuid"))
	}
	if h == nil {
		return echo.NewHTTPError(http.StatusNotFound, a.i18n.Ts("globals.messages.notFound", "name", "webhook"))
	}

	rawReq, err := readBounceBody(c)
	if err != nil {
		return err
	}

	bounces, unsubs, resp, err := h.Process(c, rawReq)
	if err != nil {
		a.log.Printf("error processing %s bounce notification for %s: %v", h.Provider, h.Channel, err)
		if echo.StatusCode(err) != 0 {
			return err
		}
		return echo.NewHTTPError(http.StatusBadRequest, a.i18n.T("globals.messages.invalidData"))
	}
	if resp != nil {
		return c.JSONBlob(http.StatusOK, resp)
	}

	// Those who unsubscribed at the provider, with the List-Unsubscribe header
	// that some providers put in place of listmonk's. First, as it may fail and
	// have the provider send the notification again: its bounces would be
	// recorded twice.
	if err := a.unsubscribeAtProvider(unsubs, h); err != nil {
		return err
	}

	for _, b := range bounces {
		if err := a.bounce.Record(b); err != nil {
			a.log.Printf("error recording bounce: %v", err)
		}
	}

	return c.JSON(http.StatusOK, okResp{true})
}

// unsubscribeAtProvider unsubscribes those who unsubscribed at the provider of
// the channel of h. One whose campaign message the provider sent back leaves
// the campaign's lists, as with listmonk's own unsubscribe link. Any other
// (an e-mail that was not a campaign's, one sent before listmonk asked the
// provider for it, or one of a campaign since deleted) leaves all their lists:
// which lists cannot be known, and the provider will not stop sending to them.
func (a *App) unsubscribeAtProvider(unsubs []models.ProviderUnsubscribe, h *bounce.Hook) error {
	var emails []string
	for _, u := range unsubs {
		if !reUUID.MatchString(u.CampaignUUID) {
			emails = append(emails, u.Email)
			continue
		}
		found, n, err := a.core.UnsubscribeByCampaignEmail(u.CampaignUUID, u.Email)
		if err != nil {
			return err
		}
		if !found {
			emails = append(emails, u.Email)
			continue
		}
		if n > 0 {
			a.log.Printf("unsubscribed a subscriber from a campaign's lists who unsubscribed at %s (%s)", h.Provider, h.Channel)
		}
	}

	if len(emails) > 0 {
		n, err := a.core.UnsubscribeByEmails(emails)
		if err != nil {
			return err
		}
		if n > 0 {
			a.log.Printf("unsubscribed %d subscriber(s) from all lists who unsubscribed at %s (%s)", n, h.Provider, h.Channel)
		}
	}

	return nil
}

// readBounceBody reads a bounce request's body, kept whole as the bounce's meta.
func readBounceBody(c *echo.Context) ([]byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, 1<<20))
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			return nil, echo.NewHTTPError(http.StatusRequestEntityTooLarge, http.StatusText(http.StatusRequestEntityTooLarge))
		}
		return nil, echo.NewHTTPError(http.StatusBadRequest, http.StatusText(http.StatusBadRequest))
	}
	return b, nil
}

func (a *App) validateBounceFields(b models.Bounce) (models.Bounce, error) {
	if b.Email == "" && b.SubscriberUUID == "" {
		return b, echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidFields", "name", "email / subscriber_uuid"))
	}

	if b.SubscriberUUID != "" && !reUUID.MatchString(b.SubscriberUUID) {
		return b, echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidFields", "name", "subscriber_uuid"))
	}

	if b.Email != "" {
		em, err := a.importer.SanitizeEmail(b.Email)
		if err != nil {
			return b, echo.NewHTTPError(http.StatusBadRequest, err.Error())
		}
		b.Email = em
	}

	if b.Type != models.BounceTypeHard && b.Type != models.BounceTypeSoft && b.Type != models.BounceTypeComplaint {
		return b, echo.NewHTTPError(http.StatusBadRequest, a.i18n.Ts("globals.messages.invalidFields", "name", "type"))
	}

	return b, nil
}
