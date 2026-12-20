package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Older botocore speaks the query protocol, served from the same cwMetrics
// store and helpers.

const (
	cwQueryNamespace = "http://monitoring.amazonaws.com/doc/2010-08-01/"
	cwQueryXmlns     = `xmlns="` + cwQueryNamespace + `"`
)

func registerCloudWatchMetricsQuery(r *AWSQueryRouter) {
	r.Register("PutMetricData", handleCWQueryPutMetricData)
	r.Register("GetMetricStatistics", handleCWQueryGetMetricStatistics)
	r.Register("ListMetrics", handleCWQueryListMetrics)
}

func cwQueryDimensions(r *http.Request, prefix string) []CWDimension {
	var dims []CWDimension
	for i := 1; ; i++ {
		name := r.FormValue(fmt.Sprintf("%s.member.%d.Name", prefix, i))
		if name == "" {
			break
		}
		dims = append(dims, CWDimension{Name: name, Value: r.FormValue(fmt.Sprintf("%s.member.%d.Value", prefix, i))})
	}
	return dims
}

func handleCWQueryPutMetricData(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		cwQueryError(w, "InvalidParameterValue", "Invalid request body")
		return
	}
	items, perr := cwQueryMetricInputs(r, "MetricData")
	for i := 1; perr == nil; i++ {
		prefix := fmt.Sprintf("EntityMetricData.member.%d", i)
		if !cwQueryHasPrefix(r, prefix+".") {
			break
		}
		var entity []cwMetricInput
		entity, perr = cwQueryMetricInputs(r, prefix+".MetricData")
		items = append(items, entity...)
	}
	if perr == nil {
		perr = cwIngestMetricData(r.FormValue("Namespace"), items)
	}
	if perr != nil {
		cwQueryError(w, perr.Code, perr.Message)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<PutMetricDataResponse %s><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></PutMetricDataResponse>`,
		cwQueryXmlns, sim.NewUUID())
}

func cwQueryHasPrefix(r *http.Request, prefix string) bool {
	for k := range r.Form {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

// cwQueryMetricInputs reads the MetricDatum list under prefix.
func cwQueryMetricInputs(r *http.Request, prefix string) ([]cwMetricInput, *cwPutError) {
	number := func(field string) (*float64, *cwPutError) {
		v := r.FormValue(field)
		if v == "" {
			return nil, nil
		}
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter %s is not a valid number.", field)}
		}
		return &f, nil
	}
	numbers := func(field string) ([]float64, *cwPutError) {
		var out []float64
		for j := 1; ; j++ {
			v, perr := number(fmt.Sprintf("%s.member.%d", field, j))
			if perr != nil || v == nil {
				return out, perr
			}
			out = append(out, *v)
		}
	}
	var items []cwMetricInput
	for i := 1; ; i++ {
		base := fmt.Sprintf("%s.member.%d", prefix, i)
		if !cwQueryHasPrefix(r, base+".") {
			return items, nil
		}
		it := cwMetricInput{
			MetricName: r.FormValue(base + ".MetricName"),
			Dimensions: cwQueryDimensions(r, base+".Dimensions"),
			Unit:       r.FormValue(base + ".Unit"),
		}
		if t := r.FormValue(base + ".Timestamp"); t != "" {
			parsed, err := time.Parse(time.RFC3339, t)
			if err != nil {
				return nil, &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter %s.Timestamp is not a valid timestamp.", base)}
			}
			it.Timestamp = parsed
		}
		var perr *cwPutError
		if it.Value, perr = number(base + ".Value"); perr != nil {
			return nil, perr
		}
		if cwQueryHasPrefix(r, base+".StatisticValues.") {
			set := &cwStatisticSetInput{}
			for _, member := range []struct {
				name string
				into **float64
			}{{"SampleCount", &set.SampleCount}, {"Sum", &set.Sum}, {"Minimum", &set.Minimum}, {"Maximum", &set.Maximum}} {
				if *member.into, perr = number(base + ".StatisticValues." + member.name); perr != nil {
					return nil, perr
				}
			}
			it.StatisticValues = set
		}
		if it.Values, perr = numbers(base + ".Values"); perr != nil {
			return nil, perr
		}
		if it.Counts, perr = numbers(base + ".Counts"); perr != nil {
			return nil, perr
		}
		if v := r.FormValue(base + ".StorageResolution"); v != "" {
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil {
				return nil, &cwPutError{"InvalidParameterValue", fmt.Sprintf("The parameter %s.StorageResolution is not a valid integer.", base)}
			}
			it.StorageResolution = &n
		}
		items = append(items, it)
	}
}

func handleCWQueryGetMetricStatistics(w http.ResponseWriter, r *http.Request) {
	var period int64
	if p := r.FormValue("Period"); p != "" {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			cwQueryError(w, "InvalidParameterValue", "The parameter Period is not a valid integer.")
			return
		}
		period = n
	}
	list := func(name string) []string {
		var out []string
		for i := 1; ; i++ {
			s := r.FormValue(fmt.Sprintf("%s.member.%d", name, i))
			if s == "" {
				return out
			}
			out = append(out, s)
		}
	}
	metricName := r.FormValue("MetricName")
	points, perr := cwMetricStatistics(cwStatsRequest{
		Namespace: r.FormValue("Namespace"), MetricName: metricName, Dimensions: cwQueryDimensions(r, "Dimensions"),
		Start: cwParseTimeUnix(r.FormValue("StartTime")), End: cwParseTimeUnix(r.FormValue("EndTime")), Period: period,
		Statistics: list("Statistics"), Extended: list("ExtendedStatistics"), Unit: r.FormValue("Unit"),
	})
	if perr != nil {
		cwQueryError(w, perr.Code, perr.Message)
		return
	}
	var out strings.Builder
	for _, p := range points {
		out.WriteString("<member>")
		fmt.Fprintf(&out, "<Timestamp>%s</Timestamp>", time.Unix(p.Timestamp, 0).UTC().Format(time.RFC3339))
		for _, v := range p.Basic {
			fmt.Fprintf(&out, "<%s>%s</%s>", v.Name, cwFormatFloat(v.Value), v.Name)
		}
		if len(p.Extended) > 0 {
			out.WriteString("<ExtendedStatistics>")
			for _, v := range p.Extended {
				fmt.Fprintf(&out, "<entry><key>%s</key><value>%s</value></entry>", xmlEscape(v.Name), cwFormatFloat(v.Value))
			}
			out.WriteString("</ExtendedStatistics>")
		}
		fmt.Fprintf(&out, "<Unit>%s</Unit>", xmlEscape(p.Unit))
		out.WriteString("</member>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetMetricStatisticsResponse %s><GetMetricStatisticsResult><Label>%s</Label><Datapoints>%s</Datapoints></GetMetricStatisticsResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></GetMetricStatisticsResponse>`,
		cwQueryXmlns, xmlEscape(metricName), out.String(), sim.NewUUID())
}

func handleCWQueryListMetrics(w http.ResponseWriter, r *http.Request) {
	f := cwListMetricsFilter{
		Namespace: r.FormValue("Namespace"), MetricName: r.FormValue("MetricName"),
		RecentlyActive: r.FormValue("RecentlyActive"), NextToken: r.FormValue("NextToken"),
	}
	for i := 1; r.Form.Has(fmt.Sprintf("Dimensions.member.%d.Name", i)); i++ {
		f.Dimensions = append(f.Dimensions, struct {
			Name  string `json:"Name"`
			Value string `json:"Value"`
		}{r.FormValue(fmt.Sprintf("Dimensions.member.%d.Name", i)), r.FormValue(fmt.Sprintf("Dimensions.member.%d.Value", i))})
	}
	metrics, next, refusal := cwListMetrics(f)
	if refusal != "" {
		cwQueryError(w, "InvalidParameterValue", refusal)
		return
	}
	var members strings.Builder
	for _, d := range metrics {
		members.WriteString("<member>")
		fmt.Fprintf(&members, "<Namespace>%s</Namespace><MetricName>%s</MetricName>", xmlEscape(d.Namespace), xmlEscape(d.MetricName))
		members.WriteString("<Dimensions>")
		for _, dim := range d.Dimensions {
			fmt.Fprintf(&members, "<member><Name>%s</Name><Value>%s</Value></member>", xmlEscape(dim.Name), xmlEscape(dim.Value))
		}
		members.WriteString("</Dimensions></member>")
	}
	token := ""
	if next != "" {
		token = "<NextToken>" + xmlEscape(next) + "</NextToken>"
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListMetricsResponse %s><ListMetricsResult><Metrics>%s</Metrics>%s</ListMetricsResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></ListMetricsResponse>`,
		cwQueryXmlns, members.String(), token, sim.NewUUID())
}

func cwParseTimeUnix(s string) float64 {
	if s == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return float64(t.Unix())
	}
	return 0
}

func cwFormatFloat(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func cwQueryError(w http.ResponseWriter, code, message string) {
	awsWriteError(w, awsErrorEnvelope{Protocol: awsQuery, Namespace: cwQueryNamespace}, http.StatusBadRequest, code, message, "")
}

// The model's awsQueryError trait gives ResourceNotFoundException status 404.
func cwQueryNotFound(w http.ResponseWriter, message string) {
	awsWriteError(w, awsErrorEnvelope{Protocol: awsQuery, Namespace: cwQueryNamespace}, http.StatusNotFound, "ResourceNotFoundException", message, "")
}
