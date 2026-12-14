package tests

import (
	"net/http"
	"testing"
)

func TestVNetPrivateEndpointVNetPolicies(t *testing.T) {
	const noPolicy = `{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`
	const enabled = `{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]},"privateEndpointVNetPolicies":"Enabled"}}`
	cases := []struct {
		name   string
		before string
		body   string
		status int
		want   string
	}{
		{name: "create without policy", body: noPolicy, status: http.StatusCreated, want: "Disabled"},
		{name: "create with policy", body: enabled, status: http.StatusCreated, want: "Enabled"},
		{name: "enable on update", before: noPolicy, body: enabled, status: http.StatusOK, want: "Enabled"},
		{name: "omit on update", before: enabled, body: noPolicy, status: http.StatusOK, want: "Disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := setupServer()
			defer ts.Close()
			const av = "?api-version=2023-09-01"
			const vnets = "/providers/Microsoft.Network/virtualNetworks"
			subscription := ts.URL + "/subscriptions/sub1"
			groupList := subscription + "/resourceGroups/rg1" + vnets
			vnet := groupList + "/vnet1" + av

			checkPolicy := func(route string, resource map[string]interface{}) {
				t.Helper()
				props, _ := resource["properties"].(map[string]interface{})
				if got := props["privateEndpointVNetPolicies"]; got != tc.want {
					t.Errorf("%s privateEndpointVNetPolicies = %v, want %q", route, got, tc.want)
				}
			}

			if tc.before != "" {
				resp := doRequest(t, "PUT", vnet, tc.before)
				resp.Body.Close()
				expectStatus(t, resp, http.StatusCreated)
			}
			resp := doRequest(t, "PUT", vnet, tc.body)
			expectStatus(t, resp, tc.status)
			resource := decodeJSON(t, resp)
			resp.Body.Close()
			checkPolicy("PUT", resource)

			resp = doRequest(t, "GET", vnet, "")
			expectStatus(t, resp, http.StatusOK)
			resource = decodeJSON(t, resp)
			resp.Body.Close()
			checkPolicy("GET", resource)

			for _, list := range []struct{ name, url string }{
				{name: "resource group LIST", url: groupList},
				{name: "subscription LIST", url: subscription + vnets},
			} {
				resp = doRequest(t, "GET", list.url+av, "")
				expectStatus(t, resp, http.StatusOK)
				items, _ := decodeJSON(t, resp)["value"].([]interface{})
				resp.Body.Close()
				if len(items) != 1 {
					t.Fatalf("%s returned %d VNets, want 1", list.name, len(items))
				}
				resource, _ := items[0].(map[string]interface{})
				checkPolicy(list.name, resource)
			}
		})
	}
}

func TestVNetSubnetLifecycle(t *testing.T) {
	ts := setupServer()
	defer ts.Close()
	base := ts.URL + "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.Network/virtualNetworks"
	av := "?api-version=2023-09-01"

	// Create VNet
	resp := doRequest(t, "PUT", base+"/vnet1"+av,
		`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`)
	resp.Body.Close()
	expectStatus(t, resp, 201)

	// Create Subnet
	resp = doRequest(t, "PUT", base+"/vnet1/subnets/web"+av,
		`{"properties":{"addressPrefix":"10.0.1.0/24"}}`)
	defer resp.Body.Close()
	expectStatus(t, resp, 201)

	m := decodeJSON(t, resp)
	if m["name"] != "web" {
		t.Fatalf("expected subnet name=web, got %v", m["name"])
	}
	props := m["properties"].(map[string]interface{})
	if props["provisioningState"] != "Succeeded" {
		t.Fatalf("expected provisioningState=Succeeded")
	}

	// List subnets
	resp = doRequest(t, "GET", base+"/vnet1/subnets"+av, "")
	list := decodeJSON(t, resp)
	subnets := list["value"].([]interface{})
	if len(subnets) != 1 {
		t.Fatalf("expected 1 subnet, got %d", len(subnets))
	}

	// Delete VNet cascades subnets
	doRequest(t, "DELETE", base+"/vnet1"+av, "").Body.Close()
	resp = doRequest(t, "GET", base+"/vnet1/subnets/web"+av, "")
	defer resp.Body.Close()
	expectStatus(t, resp, 404)
}

func TestSubnetOnNonexistentVNet(t *testing.T) {
	ts := setupServer()
	defer ts.Close()
	base := ts.URL + "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.Network/virtualNetworks"
	av := "?api-version=2023-09-01"

	resp := doRequest(t, "PUT", base+"/nope/subnets/web"+av,
		`{"properties":{"addressPrefix":"10.0.1.0/24"}}`)
	defer resp.Body.Close()
	expectStatus(t, resp, 404)
}

func TestSubnetNetworkSecurityGroupAssociation(t *testing.T) {
	ts := setupServer()
	defer ts.Close()
	vnetBase := ts.URL + "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.Network/virtualNetworks"
	nsgBase := ts.URL + "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.Network/networkSecurityGroups"
	av := "?api-version=2023-09-01"

	// Create NSG
	resp := doRequest(t, "PUT", nsgBase+"/nsg1"+av, `{"location":"eastus"}`)
	resp.Body.Close()
	expectStatus(t, resp, 201)

	// Create VNet
	resp = doRequest(t, "PUT", vnetBase+"/vnet1"+av,
		`{"location":"eastus","properties":{"addressSpace":{"addressPrefixes":["10.0.0.0/16"]}}}`)
	resp.Body.Close()
	expectStatus(t, resp, 201)

	// Create Subnet WITHOUT NSG
	resp = doRequest(t, "PUT", vnetBase+"/vnet1/subnets/web"+av,
		`{"properties":{"addressPrefix":"10.0.1.0/24"}}`)
	expectStatus(t, resp, 201)
	m := decodeJSON(t, resp)
	resp.Body.Close()
	props := m["properties"].(map[string]interface{})
	if _, ok := props["networkSecurityGroup"]; ok {
		t.Fatalf("expected no networkSecurityGroup initially")
	}

	// Update Subnet WITH NSG association
	nsgID := "/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.Network/networkSecurityGroups/nsg1"
	resp = doRequest(t, "PUT", vnetBase+"/vnet1/subnets/web"+av,
		`{"properties":{"addressPrefix":"10.0.1.0/24","networkSecurityGroup":{"id":"`+nsgID+`"}}}`)
	expectStatus(t, resp, 200)
	m = decodeJSON(t, resp)
	resp.Body.Close()
	props = m["properties"].(map[string]interface{})
	nsg, ok := props["networkSecurityGroup"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected networkSecurityGroup in response")
	}
	if nsg["id"] != nsgID {
		t.Fatalf("expected nsg id=%s, got %v", nsgID, nsg["id"])
	}

	// Get subnet and verify NSG is persisted
	resp = doRequest(t, "GET", vnetBase+"/vnet1/subnets/web"+av, "")
	expectStatus(t, resp, 200)
	m = decodeJSON(t, resp)
	resp.Body.Close()
	props = m["properties"].(map[string]interface{})
	nsg, ok = props["networkSecurityGroup"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected networkSecurityGroup in GET response")
	}
	if nsg["id"] != nsgID {
		t.Fatalf("expected persisted nsg id=%s, got %v", nsgID, nsg["id"])
	}

	// Remove NSG association (update with empty networkSecurityGroup)
	resp = doRequest(t, "PUT", vnetBase+"/vnet1/subnets/web"+av,
		`{"properties":{"addressPrefix":"10.0.1.0/24"}}`)
	expectStatus(t, resp, 200)
	m = decodeJSON(t, resp)
	resp.Body.Close()
	props = m["properties"].(map[string]interface{})
	if _, ok := props["networkSecurityGroup"]; ok {
		t.Fatalf("expected no networkSecurityGroup after removal")
	}

	// Cleanup
	doRequest(t, "DELETE", vnetBase+"/vnet1"+av, "").Body.Close()
	doRequest(t, "DELETE", nsgBase+"/nsg1"+av, "").Body.Close()
}
